package auth

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var ErrKeyChanged = errors.New("个人 MCP Key 已变化，请刷新后重试")

type PersonalKeyInfo struct {
	Prefix     string     `json:"key_prefix"`
	Enabled    bool       `json:"enabled"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

type PersonalKeyResult struct {
	Key    PersonalKeyInfo `json:"key"`
	RawKey string          `json:"raw_key,omitempty"`
}

// 旧版只认识未加域前缀的摘要；回滚时不能把个人凭据当成空范围的共享 Key。
func MCPKeyHash(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "oap_") {
		raw = "personal\x00" + raw
	}
	return hex.EncodeToString(digest(raw))
}

func disablePersonalKey(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE analytics_mcp_key SET enabled=0,key_hash=? WHERE owner_user_id=? AND enabled=1`, randomToken(32), id)
	return err
}

// PersonalKey 与禁用、授权、离职处理都先锁用户行。首次并发领取仅一方拿到明文。
func (s *Store) PersonalKey(ctx context.Context, actor User, expectedPrefix string) (PersonalKeyResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PersonalKeyResult{}, err
	}
	defer tx.Rollback()
	var role string
	var all bool
	var rawFeatures []byte
	var expiresAt sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT role,(all_games OR data_scopes_json IS NOT NULL),feature_permissions_json,DATE_FORMAT(expires_at,'%Y-%m-%d') FROM analytics_user WHERE id=? AND sso_user_id=? AND status='active' AND sso_status='normal' FOR UPDATE`, actor.ID, actor.SSOUserID).Scan(&role, &all, &rawFeatures, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return PersonalKeyResult{}, ErrDenied
	}
	if err != nil {
		return PersonalKeyResult{}, err
	}
	if !validRole(role) {
		return PersonalKeyResult{}, ErrDenied
	}
	u := User{Role: role, Status: "active", SSOStatus: "normal"}
	if role != SuperAdmin && expiresAt.Valid && expiresAt.String != "" {
		v := expiresAt.String
		u.ExpiresAt = &v
	}
	if rawFeatures != nil {
		var parsed []string
		if json.Unmarshal(rawFeatures, &parsed) != nil {
			return PersonalKeyResult{}, ErrDenied
		}
		u.Features = parsed
	}
	u.applyRole()
	if u.Expired {
		return PersonalKeyResult{}, ErrExpired
	}
	if !u.Can("dashboard.read") {
		return PersonalKeyResult{}, ErrDenied
	}
	if !all {
		var allowed bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM analytics_user_game WHERE user_id=? AND game_id>0)`, actor.ID).Scan(&allowed); err != nil {
			return PersonalKeyResult{}, err
		}
		if !allowed {
			return PersonalKeyResult{}, ErrDenied
		}
	}
	var info PersonalKeyInfo
	// 同账号操作已由用户行串行化；首次领取时不对尚不存在的 Key 加间隙锁。
	err = tx.QueryRowContext(ctx, `SELECT key_prefix,enabled,last_used_at FROM analytics_mcp_key WHERE owner_user_id=?`, actor.ID).Scan(&info.Prefix, &info.Enabled, &info.LastUsedAt)
	first := errors.Is(err, sql.ErrNoRows)
	if !first && err != nil {
		return PersonalKeyResult{}, err
	}
	action := "mcp_issue"
	if expectedPrefix != "" {
		if !info.Enabled || expectedPrefix != info.Prefix {
			return PersonalKeyResult{}, ErrKeyChanged
		}
		action = "mcp_reset"
	} else if !first && (!info.Enabled || info.Prefix != "") {
		return PersonalKeyResult{Key: info}, nil
	}
	raw := "oap_" + randomToken(32)
	info = PersonalKeyInfo{Prefix: raw[:20], Enabled: true}
	by := subject(actor.SSOUserID)
	if first {
		_, err = tx.ExecContext(ctx, `INSERT INTO analytics_mcp_key (owner_user_id,name,key_prefix,key_hash,role,allowed_game_ids_json,allow_semantic_sql,created_by) VALUES (?,?,?,?,'personal','[-1]',0,?)`, actor.ID, by, info.Prefix, MCPKeyHash(raw), by)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE analytics_mcp_key SET key_prefix=?,key_hash=?,last_used_at=NULL,last_used_ip='' WHERE owner_user_id=?`, info.Prefix, MCPKeyHash(raw), actor.ID)
	}
	if err != nil {
		return PersonalKeyResult{}, err
	}
	if err = audit(ctx, tx, by, action, actor.SSOUserID, ""); err != nil {
		return PersonalKeyResult{}, err
	}
	if err = tx.Commit(); err != nil {
		return PersonalKeyResult{}, err
	}
	return PersonalKeyResult{Key: info, RawKey: raw}, nil
}

// MCPUser 在同一查询里复核凭据、账号和游戏范围，防止跨两次读取拼出过期的授权。
func (s *Store) MCPUser(ctx context.Context, id uint64, hash string) (User, error) {
	users, err := s.users(ctx, `WHERE k.id=? AND k.key_hash=? AND k.enabled=1 AND k.key_prefix<>''`, id, hash)
	if err != nil {
		return User{}, err
	}
	if len(users) != 1 || users[0].Expired || !users[0].Can("dashboard.read") || (!users[0].AllGames && len(users[0].AllowedGameIDs) == 0) {
		return User{}, ErrDenied
	}
	return users[0], nil
}
