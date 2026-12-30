// Package mcpserver 提供标准 Streamable HTTP MCP Server、API Key 权限管控、限流与调用审计。
package mcpserver

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"hitall.com/middle-platform/analytics-service/internal/auth"
)

var (
	ErrMCPNotInitialized = errors.New("MCP 数据表尚未初始化，请先在独立库 ops_analytics 执行 db/ops_analytics/schema.sql")
	ErrNotFound          = errors.New("记录不存在")
	ErrBadRequest        = errors.New("参数不合法")
)

const (
	RoleReadonly     = "readonly"
	RoleMonitorAdmin = "monitor_admin"
)

type APIKey struct {
	DataScopes       []auth.DataScope `json:"-"`
	MaxLookbackDays  *int             `json:"-"`
	SSOUserID        int64            `json:"-"`
	AllGames         bool             `json:"-"`
	CanReadMonitor   bool             `json:"-"`
	CanViewIngest    bool             `json:"-"`
	IsSuperAdmin     bool             `json:"-"`
	ID               uint64           `json:"id"`
	Name             string           `json:"name"`
	KeyPrefix        string           `json:"key_prefix"`
	KeyHash          string           `json:"-"`
	Role             string           `json:"role"`
	AllowedGameIDs   []int64          `json:"allowed_game_ids"`
	AllowSemanticSQL bool             `json:"allow_semantic_sql"`
	RateLimitPerMin  int              `json:"rate_limit_per_min"`
	Enabled          bool             `json:"enabled"`
	LastUsedAt       *time.Time       `json:"last_used_at"`
	LastUsedIP       string           `json:"last_used_ip"`
	CreatedBy        string           `json:"created_by"`
	CreatedAt        time.Time        `json:"created_at"`
	UpdatedAt        time.Time        `json:"updated_at"`
}

type AuditLog struct {
	SSOUserID   int64     `json:"sso_user_id,omitempty"`
	ID          uint64    `json:"id"`
	KeyID       uint64    `json:"key_id"`
	KeyName     string    `json:"key_name"`
	ToolName    string    `json:"tool_name"`
	GameID      int64     `json:"game_id"`
	ArgsSummary string    `json:"args_summary"`
	Status      string    `json:"status"`
	DurationMs  int       `json:"duration_ms"`
	ErrorMsg    string    `json:"error_msg"`
	ClientIP    string    `json:"client_ip"`
	CreatedAt   time.Time `json:"created_at"`
}

// GenerateRawKey 生成高熵 MCP API Key（oam_ 前缀）及其前缀与 SHA-256 哈希。
func GenerateRawKey() (rawKey, prefix, hash string, err error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", "", "", err
	}
	rawKey = "oam_" + base64.RawURLEncoding.EncodeToString(buf[:])
	prefix = rawKey
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}
	hash = HashKey(rawKey)
	return rawKey, prefix, hash, nil
}

func HashKey(rawKey string) string {
	return auth.MCPKeyHash(rawKey)
}

func mapDBErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1146 {
		return ErrMCPNotInitialized
	}
	return err
}

func validateRole(role string) string {
	role = strings.ToLower(strings.TrimSpace(role))
	if role == RoleMonitorAdmin {
		return RoleMonitorAdmin
	}
	return RoleReadonly
}

type Store struct {
	users *auth.Store
	db    *sql.DB
}

func NewStore(db *sql.DB, users *auth.Store) *Store {
	return &Store{db: db, users: users}
}

func scanKey(scanner interface{ Scan(...any) error }) (APIKey, error) {
	var k APIKey
	var gamesJSON string
	var allowSQL, enabled int
	var lastUsed sql.NullTime
	err := scanner.Scan(
		&k.ID, &k.Name, &k.KeyPrefix, &k.KeyHash, &k.Role,
		&gamesJSON, &allowSQL, &k.RateLimitPerMin, &enabled,
		&lastUsed, &k.LastUsedIP, &k.CreatedBy, &k.CreatedAt, &k.UpdatedAt,
	)
	if err != nil {
		return APIKey{}, err
	}
	k.AllowSemanticSQL = allowSQL == 1
	k.Enabled = enabled == 1
	k.AllowedGameIDs = []int64{}
	if gamesJSON != "" {
		_ = json.Unmarshal([]byte(gamesJSON), &k.AllowedGameIDs)
	}
	if lastUsed.Valid {
		t := lastUsed.Time
		k.LastUsedAt = &t
	}
	return k, nil
}

const keySelectCols = `id, name, key_prefix, key_hash, role, allowed_game_ids_json, allow_semantic_sql, rate_limit_per_min, enabled, last_used_at, last_used_ip, created_by, created_at, updated_at`

func (s *Store) CreateKey(ctx context.Context, k APIKey) (APIKey, string, error) {
	if s == nil || s.db == nil {
		return APIKey{}, "", ErrMCPNotInitialized
	}
	k.Name = strings.TrimSpace(k.Name)
	if k.Name == "" || len([]rune(k.Name)) > 120 {
		return APIKey{}, "", fmt.Errorf("%w: Key 名称不能为空且不超过 120 字", ErrBadRequest)
	}
	k.Role = validateRole(k.Role)
	if k.RateLimitPerMin <= 0 {
		k.RateLimitPerMin = 60
	}
	if k.RateLimitPerMin > 600 {
		return APIKey{}, "", fmt.Errorf("%w: rate_limit_per_min 必须在 1 到 600 之间", ErrBadRequest)
	}
	if k.AllowedGameIDs == nil {
		k.AllowedGameIDs = []int64{}
	}
	rawKey, prefix, hash, err := GenerateRawKey()
	if err != nil {
		return APIKey{}, "", err
	}
	gamesJSON, _ := json.Marshal(k.AllowedGameIDs)
	allowSQL, enabled := 0, 0
	if k.AllowSemanticSQL {
		allowSQL = 1
	}
	if k.Enabled {
		enabled = 1
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO analytics_mcp_key (name, key_prefix, key_hash, role, allowed_game_ids_json, allow_semantic_sql, rate_limit_per_min, enabled, created_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		k.Name, prefix, hash, k.Role, string(gamesJSON), allowSQL, k.RateLimitPerMin, enabled, truncate(k.CreatedBy, 128),
	)
	if err != nil {
		return APIKey{}, "", mapDBErr(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return APIKey{}, "", err
	}
	created, err := s.GetKey(ctx, uint64(id))
	return created, rawKey, err
}

func (s *Store) GetKey(ctx context.Context, id uint64) (APIKey, error) {
	if s == nil || s.db == nil {
		return APIKey{}, ErrMCPNotInitialized
	}
	k, err := scanKey(s.db.QueryRowContext(ctx, "SELECT "+keySelectCols+" FROM analytics_mcp_key WHERE role<>'personal' AND id = ?", id))
	return k, mapDBErr(err)
}

func (s *Store) LookupByHash(ctx context.Context, hash string) (APIKey, error) {
	if s == nil || s.db == nil {
		return APIKey{}, ErrMCPNotInitialized
	}
	k, err := scanKey(s.db.QueryRowContext(ctx, "SELECT "+keySelectCols+" FROM analytics_mcp_key WHERE key_hash = ?", hash))
	if err != nil {
		return APIKey{}, mapDBErr(err)
	}
	if s.users != nil {
		// SSO 模式下仅接受个人 MCP Key，不再认可任何历史手动 Key。
		if k.Role != "personal" || !k.Enabled {
			return APIKey{}, ErrNotFound
		}
		u, err := s.users.MCPUser(ctx, k.ID, hash)
		if errors.Is(err, auth.ErrDenied) {
			return APIKey{}, ErrNotFound
		}
		if err != nil {
			return APIKey{}, mapDBErr(err)
		}
		k.SSOUserID, k.AllGames, k.AllowedGameIDs, k.DataScopes = u.SSOUserID, u.AllGames, u.AllowedGameIDs, u.DataScopes
		k.MaxLookbackDays = auth.CloneIntPtr(u.MaxLookbackDays)
		k.AllowSemanticSQL = true
		k.CanReadMonitor = u.Can("monitor.read") || u.Can("monitor.manage") || u.Can("users.manage")
		k.CanViewIngest = u.Can("monitor.manage") || u.Can("users.manage")
		k.IsSuperAdmin = u.Can("users.manage")
		k.Role = RoleReadonly
		if u.Can("monitor.manage") {
			k.Role = RoleMonitorAdmin
		}
		return k, nil
	}
	if k.Role == "personal" {
		return APIKey{}, ErrNotFound
	}
	k.CanReadMonitor = true
	k.CanViewIngest = validateRole(k.Role) == RoleMonitorAdmin
	k.IsSuperAdmin = k.CanViewIngest
	return k, nil
}

func (s *Store) ListKeys(ctx context.Context) ([]APIKey, error) {
	if s == nil || s.db == nil {
		return nil, ErrMCPNotInitialized
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+keySelectCols+" FROM analytics_mcp_key WHERE role<>'personal' ORDER BY id DESC LIMIT 200")
	if err != nil {
		return nil, mapDBErr(err)
	}
	defer rows.Close()
	out := make([]APIKey, 0, 16)
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) UpdateKey(ctx context.Context, id uint64, k APIKey) (APIKey, error) {
	if s == nil || s.db == nil {
		return APIKey{}, ErrMCPNotInitialized
	}
	existing, err := s.GetKey(ctx, id)
	if err != nil {
		return APIKey{}, err
	}
	name := strings.TrimSpace(k.Name)
	if name == "" {
		name = existing.Name
	}
	role := validateRole(k.Role)
	games := k.AllowedGameIDs
	if games == nil {
		games = existing.AllowedGameIDs
	}
	rate := k.RateLimitPerMin
	if rate <= 0 {
		rate = existing.RateLimitPerMin
	}
	if rate > 600 {
		return APIKey{}, fmt.Errorf("%w: rate_limit_per_min 必须在 1 到 600 之间", ErrBadRequest)
	}
	gamesJSON, _ := json.Marshal(games)
	allowSQL, enabled := 0, 0
	if k.AllowSemanticSQL {
		allowSQL = 1
	}
	if k.Enabled {
		enabled = 1
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE analytics_mcp_key
		SET name = ?, role = ?, allowed_game_ids_json = ?, allow_semantic_sql = ?, rate_limit_per_min = ?, enabled = ?
		WHERE role<>'personal' AND id = ?`,
		name, role, string(gamesJSON), allowSQL, rate, enabled, id)
	if err != nil {
		return APIKey{}, mapDBErr(err)
	}
	return s.GetKey(ctx, id)
}

func (s *Store) DeleteKey(ctx context.Context, id uint64) error {
	if s == nil || s.db == nil {
		return ErrMCPNotInitialized
	}
	res, err := s.db.ExecContext(ctx, "DELETE FROM analytics_mcp_key WHERE role<>'personal' AND id = ?", id)
	if err != nil {
		return mapDBErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) TouchUsage(ctx context.Context, id uint64, ip string) {
	if s == nil || s.db == nil {
		return
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE analytics_mcp_key SET last_used_at = CURRENT_TIMESTAMP, last_used_ip = ? WHERE id = ?`, truncate(ip, 64), id)
}

func (s *Store) InsertAudit(ctx context.Context, log AuditLog) error {
	if s == nil || s.db == nil {
		return ErrMCPNotInitialized
	}
	cols := "key_id, key_name, tool_name, game_id, args_summary, status, duration_ms, error_msg, client_ip"
	args := []any{log.KeyID, truncate(log.KeyName, 120), truncate(log.ToolName, 64), log.GameID,
		truncate(log.ArgsSummary, 500), truncate(log.Status, 16), log.DurationMs,
		truncate(log.ErrorMsg, 500), truncate(log.ClientIP, 64)}
	if log.SSOUserID > 0 {
		cols += ",sso_user_id"
		args = append(args, log.SSOUserID)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO analytics_mcp_audit_log (`+cols+`) VALUES (?`+strings.Repeat(",?", len(args)-1)+`)`, args...)
	return mapDBErr(err)
}

func (s *Store) ListAudit(ctx context.Context, keyID uint64, limit int) ([]AuditLog, error) {
	if s == nil || s.db == nil {
		return nil, ErrMCPNotInitialized
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	owner := "0"
	if s.users != nil {
		owner = "COALESCE(sso_user_id,0)"
	}
	q := `SELECT id,key_id,key_name,tool_name,game_id,args_summary,status,duration_ms,error_msg,client_ip,created_at,` + owner + ` FROM analytics_mcp_audit_log`
	var args []any
	if keyID > 0 {
		q += " WHERE key_id = ?"
		args = append(args, keyID)
	}
	q += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapDBErr(err)
	}
	defer rows.Close()
	out := make([]AuditLog, 0, 32)
	for rows.Next() {
		var l AuditLog
		if err := rows.Scan(&l.ID, &l.KeyID, &l.KeyName, &l.ToolName, &l.GameID, &l.ArgsSummary, &l.Status, &l.DurationMs, &l.ErrorMsg, &l.ClientIP, &l.CreatedAt, &l.SSOUserID); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) ListAuditBySSOUser(ctx context.Context, ssoUserID int64, limit int) ([]AuditLog, error) {
	if s == nil || s.db == nil {
		return nil, ErrMCPNotInitialized
	}
	if ssoUserID <= 0 {
		return []AuditLog{}, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,key_id,key_name,tool_name,game_id,args_summary,status,duration_ms,error_msg,client_ip,created_at,COALESCE(sso_user_id,0) FROM analytics_mcp_audit_log WHERE sso_user_id = ? ORDER BY id DESC LIMIT ?`,
		ssoUserID, limit,
	)
	if err != nil {
		return nil, mapDBErr(err)
	}
	defer rows.Close()
	out := make([]AuditLog, 0, limit)
	for rows.Next() {
		var l AuditLog
		if err := rows.Scan(&l.ID, &l.KeyID, &l.KeyName, &l.ToolName, &l.GameID, &l.ArgsSummary, &l.Status, &l.DurationMs, &l.ErrorMsg, &l.ClientIP, &l.CreatedAt, &l.SSOUserID); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func truncate(s string, maxRunes int) string {
	rs := []rune(strings.TrimSpace(s))
	if len(rs) <= maxRunes {
		return string(rs)
	}
	return string(rs[:maxRunes])
}
