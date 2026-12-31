package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/settings"
)

var (
	ErrDenied        = errors.New("账号已停用或未获授权")
	ErrExpired       = errors.New("账号已过期，请联系管理员延长有效期")
	ErrLastAdmin     = errors.New("请至少保留一名可用的超级管理员")
	ErrPending       = errors.New("请先分配业务权限和游戏范围")
	ErrUserExists    = errors.New("该 SSO ID 已存在")
	ErrPreauthLogged = errors.New("该账号已登录或存在关联记录，无法撤销预授权，请使用禁用")
)

type UserExistsError struct {
	User User
}

func (e UserExistsError) Error() string {
	switch e.User.SSOStatus {
	case "banned":
		return "该 SSO ID 已被 SSO 封禁，无法预授权"
	case "resigned":
		return "该 SSO ID 已在 SSO 离职，无法预授权"
	}
	label := map[string]string{"pending": "待授权", "active": "已启用", "disabled": "已禁用"}[e.User.Status]
	if label == "" {
		label = e.User.Status
	}
	name := strings.TrimSpace(e.User.Name)
	if name == "" {
		name = strings.TrimSpace(e.User.Username)
	}
	if name != "" {
		return fmt.Sprintf("该 SSO ID 已存在（%s，状态：%s），请直接在用户列表中修改权限", name, label)
	}
	return fmt.Sprintf("该 SSO ID 已存在（状态：%s），请直接在用户列表中修改权限", label)
}

func (e UserExistsError) Unwrap() error { return ErrUserExists }

type Store struct {
	db  *sql.DB
	cfg settings.SSO
}

func NewStore(db *sql.DB, cfg settings.SSO) *Store { return &Store{db: db, cfg: cfg} }

const activeAdmin = `role='super_admin' AND status='active' AND sso_status='normal'`

func (s *Store) Check(ctx context.Context) error {
	for _, table := range []string{"analytics_user", "analytics_user_game", "analytics_auth_session", "analytics_auth_audit", "analytics_sso_event", "analytics_mcp_key"} {
		rows, err := s.db.QueryContext(ctx, "SELECT 1 FROM "+table+" LIMIT 0")
		if err != nil {
			return fmt.Errorf("请在运营分析库执行 db/ops_analytics/schema.sql: %w", err)
		}
		rows.Close()
	}
	rows, err := s.db.QueryContext(ctx, `SELECT k.owner_user_id,a.sso_user_id FROM analytics_mcp_key k LEFT JOIN analytics_mcp_audit_log a ON a.key_id=k.id LIMIT 0`)
	if err != nil {
		return fmt.Errorf("请先在运营分析库执行 db/ops_analytics/migrations/V0001__personal_mcp.sql: %w", err)
	}
	rows.Close()
	rows, err = s.db.QueryContext(ctx, `SELECT data_scopes_json FROM analytics_user LIMIT 0`)
	if err != nil {
		return fmt.Errorf("请先在运营分析库执行 db/ops_analytics/migrations/V0002__data_scope.sql: %w", err)
	}
	rows.Close()
	rows, err = s.db.QueryContext(ctx, `SELECT max_lookback_days FROM analytics_user LIMIT 0`)
	if err != nil {
		return fmt.Errorf("请先在运营分析库执行 db/ops_analytics/migrations/V0004__query_window.sql: %w", err)
	}
	rows.Close()
	rows, err = s.db.QueryContext(ctx, `SELECT feature_permissions_json FROM analytics_user LIMIT 0`)
	if err != nil {
		return fmt.Errorf("请先在运营分析库执行 db/ops_analytics/migrations/V0008__user_feature_permissions.sql: %w", err)
	}
	rows.Close()
	rows, err = s.db.QueryContext(ctx, `SELECT expires_at FROM analytics_user LIMIT 0`)
	if err != nil {
		return fmt.Errorf("请先在运营分析库执行 db/ops_analytics/migrations/V0009__user_expires_at.sql: %w", err)
	}
	rows.Close()
	var uniqueOwner bool
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.STATISTICS
		WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='analytics_mcp_key' AND INDEX_NAME='uk_mcp_owner'
		GROUP BY INDEX_NAME HAVING COUNT(*)=1 AND MAX(NON_UNIQUE)=0 AND MAX(COLUMN_NAME)='owner_user_id')`).Scan(&uniqueOwner)
	if err != nil {
		return err
	}
	if !uniqueOwner {
		return errors.New("缺少个人 Key 唯一索引，请执行 db/ops_analytics/migrations/V0001__personal_mcp.sql")
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM analytics_user WHERE `+activeAdmin).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		for _, id := range s.cfg.BootstrapAdminIDs {
			var existing int
			if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM analytics_user WHERE sso_user_id=?`, id).Scan(&existing); err != nil {
				return err
			}
			if existing == 0 {
				return nil
			}
		}
		return errors.New("缺少有效超级管理员，请配置尚未注册的 ANALYTICS_SSO_BOOTSTRAP_ADMIN_IDS")
	}
	return nil
}

func audit(ctx context.Context, tx *sql.Tx, actor, action string, target int64, detail string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO analytics_auth_audit (actor,action,target_sso_id,detail) VALUES (?,?,?,?)`, actor, action, target, detail)
	return err
}

// 初始权限只用于 INSERT。重复登录不得覆盖管理员授权或先于首次登录到达的封禁。
func (s *Store) Login(ctx context.Context, profile Profile, hash, ticketHash, oldHash []byte) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	role, status := "", "pending"
	var defaultDays any = DefaultMaxLookbackDays
	if slices.Contains(s.cfg.BootstrapAdminIDs, profile.ID) {
		role, status = SuperAdmin, "active"
		defaultDays = nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO analytics_user (sso_user_id,role,status,all_games,max_lookback_days) VALUES (?,?,?,?,?) ON DUPLICATE KEY UPDATE id=id`, profile.ID, role, status, role == SuperAdmin, defaultDays)
	if err != nil {
		return err
	}
	var id int64
	var userRole, local, remote string
	var expiresAt sql.NullString
	if err = tx.QueryRowContext(ctx, `SELECT id,role,status,sso_status,DATE_FORMAT(expires_at,'%Y-%m-%d') FROM analytics_user WHERE sso_user_id=? FOR UPDATE`, profile.ID).Scan(&id, &userRole, &local, &remote, &expiresAt); err != nil {
		return err
	}
	actor := subject(profile.ID)
	if remote != "normal" || (local != "pending" && local != "active") {
		if err = audit(ctx, tx, actor, "login_denied", profile.ID, local+"/"+remote); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		return ErrDenied
	}
	if userRole != SuperAdmin && expiresAt.Valid && IsDateExpired(&expiresAt.String, time.Now()) {
		if err = audit(ctx, tx, actor, "login_denied", profile.ID, "expired:"+expiresAt.String); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		return ErrExpired
	}
	if _, err = tx.ExecContext(ctx, `UPDATE analytics_user SET username=?,display_name=?,avatar=?,last_login_at=NOW() WHERE id=?`, profile.Username, profile.Name, profile.Avatar, id); err != nil {
		return err
	}
	if len(oldHash) > 0 {
		if _, err = tx.ExecContext(ctx, `UPDATE analytics_auth_session SET revoked_at=NOW() WHERE session_hash=? AND revoked_at IS NULL`, oldHash); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO analytics_auth_session (session_hash,ticket_hash,user_id,expires_at) VALUES (?,?,?,TIMESTAMPADD(SECOND,?,NOW()))`, hash, ticketHash, id, int(s.cfg.Expire.Seconds()))
	if err != nil {
		return err
	}
	if err = audit(ctx, tx, actor, "login", profile.ID, local); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// 已撤销会话的票据摘要仍保留到绝对过期，避免退出后重放。
	_, _ = s.db.ExecContext(ctx, `DELETE FROM analytics_auth_session WHERE expires_at<NOW() LIMIT 100`)
	return nil
}

const selectUser = `SELECT u.id,u.sso_user_id,u.username,u.display_name,u.avatar,u.role,u.status,u.sso_status,u.all_games,u.last_login_at,g.game_id,u.data_scopes_json,u.max_lookback_days,u.feature_permissions_json,DATE_FORMAT(u.expires_at,'%Y-%m-%d'),
 CASE WHEN k.enabled=0 THEN 'disabled' WHEN k.key_prefix<>'' THEN 'enabled' ELSE 'none' END
 FROM analytics_user u LEFT JOIN analytics_user_game g ON g.user_id=u.id
 LEFT JOIN analytics_mcp_key k ON k.owner_user_id=u.id `

func (s *Store) users(ctx context.Context, suffix string, args ...any) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, selectUser+suffix+` ORDER BY u.id DESC,g.game_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		var u User
		var last sql.NullTime
		var game sql.NullInt64
		var scopes []byte
		var rawFeatures []byte
		var maxDays sql.NullInt64
		var expiresAt sql.NullString
		if err := rows.Scan(&u.ID, &u.SSOUserID, &u.Username, &u.Name, &u.Avatar, &u.Role, &u.Status, &u.SSOStatus, &u.AllGames, &last, &game, &scopes, &maxDays, &rawFeatures, &expiresAt, &u.MCPKeyStatus); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != u.ID {
			u.AllowedGameIDs = []int64{}
			u.DataScopes = []DataScope{}
			if u.Role != SuperAdmin && maxDays.Valid && maxDays.Int64 > 0 {
				v := int(maxDays.Int64)
				u.MaxLookbackDays = &v
			}
			if u.Role != SuperAdmin && expiresAt.Valid && expiresAt.String != "" {
				v := expiresAt.String
				u.ExpiresAt = &v
			}
			if rawFeatures != nil {
				var parsed []string
				if json.Unmarshal(rawFeatures, &parsed) != nil {
					return nil, errors.New("无效的功能模块权限")
				}
				norm, ok := NormalizeFeatures(parsed)
				if !ok {
					return nil, errors.New("无效的功能模块权限")
				}
				u.Features = norm
			}
			if scopes != nil {
				if u.AllGames || json.Unmarshal(scopes, &u.DataScopes) != nil || len(u.DataScopes) == 0 || !validScopes(u.DataScopes) {
					return nil, errors.New("无效的用户数据范围")
				}
				for _, scope := range u.DataScopes {
					u.AllowedGameIDs = append(u.AllowedGameIDs, scope.GameID)
				}
			}
			if last.Valid {
				u.LastLoginAt = last.Time.UTC().Format(time.RFC3339)
			}
			u.applyRole()
			out = append(out, u)
		}
		if game.Valid && game.Int64 > 0 && !u.AllGames {
			p := &out[len(out)-1]
			if !ScopeFor(p.DataScopes, game.Int64).Restricted() {
				p.AllowedGameIDs = append(p.AllowedGameIDs, game.Int64)
			}
		}
	}
	return out, rows.Err()
}

func (s *Store) Users(ctx context.Context, id int64) ([]User, error) {
	if id == 0 {
		return s.users(ctx, "")
	}
	return s.users(ctx, `WHERE u.id=?`, id)
}

func (s *Store) UsersBySSOIDs(ctx context.Context, ssoIDs []int64) ([]User, error) {
	if s == nil || s.db == nil {
		return []User{}, nil
	}
	seen := make(map[int64]bool, len(ssoIDs))
	args := make([]any, 0, len(ssoIDs))
	for _, id := range ssoIDs {
		if id > 0 && !seen[id] {
			seen[id] = true
			args = append(args, id)
		}
	}
	if len(args) == 0 {
		return []User{}, nil
	}
	placeholders := strings.Repeat("?,", len(args))
	placeholders = placeholders[:len(placeholders)-1]
	return s.users(ctx, `WHERE u.sso_user_id IN (`+placeholders+`)`, args...)
}

func (s *Store) Session(ctx context.Context, hash []byte) (User, error) {
	users, err := s.users(ctx, `JOIN analytics_auth_session a ON a.user_id=u.id WHERE a.session_hash=? AND a.revoked_at IS NULL AND a.expires_at>NOW() AND a.last_active_at>TIMESTAMPADD(SECOND,?,NOW())`, hash, -int(s.cfg.IdleTimeout.Seconds()))
	if err != nil {
		return User{}, err
	}
	if len(users) != 1 {
		return User{}, sql.ErrNoRows
	}
	u := users[0]
	if u.SSOStatus != "normal" || (u.Status != "active" && u.Status != "pending") {
		return User{}, ErrDenied
	}
	if u.Expired {
		return User{}, ErrExpired
	}
	_, err = s.db.ExecContext(ctx, `UPDATE analytics_auth_session SET last_active_at=NOW() WHERE session_hash=? AND revoked_at IS NULL AND last_active_at<NOW()-INTERVAL 10 SECOND`, hash)
	return u, err
}

func (s *Store) Logout(ctx context.Context, hash []byte, u User) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE analytics_auth_session SET revoked_at=NOW() WHERE session_hash=? AND user_id=?`, hash, u.ID); err != nil {
		return err
	}
	if err = audit(ctx, tx, subject(u.SSOUserID), "logout", u.SSOUserID, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func revoke(ctx context.Context, tx *sql.Tx, id int64, keys bool) error {
	if _, err := tx.ExecContext(ctx, `UPDATE analytics_auth_session SET revoked_at=NOW() WHERE user_id=? AND revoked_at IS NULL`, id); err != nil {
		return err
	}
	if keys {
		return disablePersonalKey(ctx, tx, id)
	}
	return nil
}

func (s *Store) Ban(ctx context.Context, e Event) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO analytics_sso_event (event_id,event_type,sso_user_id,reason,event_time) VALUES (?,?,?,?,?)`, e.ID, e.Type, e.Data.UserID, e.Data.Reason, e.Time)
	if err != nil {
		var same int
		if check := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM analytics_sso_event WHERE event_id=? AND sso_user_id=? AND reason=? AND event_time=?`, e.ID, e.Data.UserID, e.Data.Reason, e.Time).Scan(&same); check == nil && same == 1 {
			return nil
		}
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO analytics_user (sso_user_id,sso_status) VALUES (?,?) ON DUPLICATE KEY UPDATE sso_status=IF(sso_status='resigned','resigned',?)`, e.Data.UserID, e.Data.Reason, e.Data.Reason)
	if err != nil {
		return err
	}
	var id int64
	if err = tx.QueryRowContext(ctx, `SELECT id FROM analytics_user WHERE sso_user_id=?`, e.Data.UserID).Scan(&id); err != nil {
		return err
	}
	if err = revoke(ctx, tx, id, true); err != nil {
		return err
	}
	if err = audit(ctx, tx, "sso", e.Type, e.Data.UserID, e.Data.Reason); err != nil {
		return err
	}
	return tx.Commit()
}
