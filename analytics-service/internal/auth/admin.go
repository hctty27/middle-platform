package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// 按固定顺序锁住有效管理员，避免并发降权时双方都以为还有另一位管理员。
func lockAdmins(ctx context.Context, tx *sql.Tx) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM analytics_user WHERE `+activeAdmin+` ORDER BY id FOR UPDATE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

type Change struct {
	Action  string
	Grant   Grant
	Status  string
	Enabled bool
}

func (s *Store) Change(ctx context.Context, actor User, id int64, c Change) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	admins, err := lockAdmins(ctx, tx)
	if err != nil {
		return err
	}
	if !slices.Contains(admins, actor.ID) {
		return ErrDenied
	}
	var target User
	var partial bool
	var hasFeatures bool
	var currentDays sql.NullInt64
	var currentExpires sql.NullString
	if err = tx.QueryRowContext(ctx, `SELECT sso_user_id,role,status,sso_status,data_scopes_json IS NOT NULL,feature_permissions_json IS NOT NULL,max_lookback_days,DATE_FORMAT(expires_at,'%Y-%m-%d') FROM analytics_user WHERE id=? FOR UPDATE`, id).Scan(&target.SSOUserID, &target.Role, &target.Status, &target.SSOStatus, &partial, &hasFeatures, &currentDays, &currentExpires); err != nil {
		return err
	}
	if target.SSOStatus != "normal" && c.Action != "revoke" {
		return ErrDenied
	}
	last := len(admins) == 1 && admins[0] == id
	by := subject(actor.SSOUserID)
	var detail string
	switch c.Action {
	case "permissions":
		g := c.Grant
		var featuresArg any
		if g.Role == SuperAdmin {
			g.Features = AllFeatures()
			g.AllGames = true
			g.MaxLookbackDays = nil
			g.ExpiresAt = nil
		} else {
			if g.Features != nil {
				norm, ok := NormalizeFeatures(g.Features)
				if !ok {
					return ErrDenied
				}
				g.Features = norm
				g.Role = DeriveRoleFromFeatures(norm)
				raw, err := json.Marshal(norm)
				if err != nil {
					return err
				}
				featuresArg = string(raw)
			} else if hasFeatures || !validRole(g.Role) {
				// 已拆分功能权限的账号禁止旧请求静默覆盖成单一角色。
				return ErrDenied
			} else {
				g.Features = LegacyFeaturesForRole(g.Role)
			}
			if !g.AllGames && len(g.AllowedGameIDs) == 0 {
				return ErrDenied
			}
			if !g.MaxLookbackDaysSet && g.MaxLookbackDays == nil {
				if target.Role != SuperAdmin && currentDays.Valid && currentDays.Int64 > 0 {
					v := int(currentDays.Int64)
					g.MaxLookbackDays = &v
				} else if target.Role == SuperAdmin || target.Status == "pending" {
					g.MaxLookbackDays = IntPtr(DefaultMaxLookbackDays)
				}
			}
			if !ValidLookbackDays(g.MaxLookbackDays) {
				return ErrDenied
			}
			if !g.ExpiresAtSet {
				if target.Role != SuperAdmin && currentExpires.Valid && currentExpires.String != "" {
					g.ExpiresAt = StringPtr(currentExpires.String)
				} else {
					g.ExpiresAt = nil
				}
			}
			if !ValidExpiresAt(g.ExpiresAt) {
				return ErrDenied
			}
			// 新设置的截止日期不能早于今日；保留原过期日期以允许单独调整游戏范围等其他字段。
			if g.ExpiresAt != nil && IsDateExpired(g.ExpiresAt, time.Now()) {
				if !currentExpires.Valid || currentExpires.String != *g.ExpiresAt {
					return ErrDenied
				}
			}
		}
		if last && g.Role != SuperAdmin {
			return ErrLastAdmin
		}
		// 旧管理页不认识部分授权，不能把受限游戏静默保存成整游戏。
		if partial && g.DataScopes == nil || !validScopes(g.DataScopes) {
			return ErrDenied
		}
		var scopes any
		if g.AllGames {
			g.AllowedGameIDs = []int64{}
			g.DataScopes = []DataScope{}
		} else if len(g.DataScopes) > 0 {
			for _, scope := range g.DataScopes {
				if !slices.Contains(g.AllowedGameIDs, scope.GameID) {
					return ErrDenied
				}
			}
			raw, err := json.Marshal(g.DataScopes)
			if err != nil {
				return err
			}
			scopes = string(raw)
		}
		var maxDaysArg any
		if g.MaxLookbackDays != nil {
			maxDaysArg = *g.MaxLookbackDays
		}
		var expiresArg any
		if g.ExpiresAt != nil {
			expiresArg = *g.ExpiresAt
		}
		if _, err = tx.ExecContext(ctx, `UPDATE analytics_user SET role=?,all_games=?,data_scopes_json=?,max_lookback_days=?,feature_permissions_json=?,expires_at=?,status=IF(status='pending','active',status) WHERE id=?`, g.Role, g.AllGames, scopes, maxDaysArg, featuresArg, expiresArg, id); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM analytics_user_game WHERE user_id=?`, id); err != nil {
			return err
		}
		for _, game := range g.AllowedGameIDs {
			if ScopeFor(g.DataScopes, game).Restricted() {
				continue
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO analytics_user_game (user_id,game_id,created_by) VALUES (?,?,?)`, id, game, by); err != nil {
				return err
			}
		}
		data, _ := json.Marshal(g)
		detail = string(data)
	case "status":
		if c.Status != "disabled" && c.Status != "active" {
			return ErrDenied
		}
		if last && c.Status == "disabled" {
			return ErrLastAdmin
		}
		if c.Status == "active" && !validRole(target.Role) {
			return ErrPending
		}
		if _, err = tx.ExecContext(ctx, `UPDATE analytics_user SET status=? WHERE id=?`, c.Status, id); err != nil {
			return err
		}
		if c.Status == "disabled" {
			if err = revoke(ctx, tx, id, true); err != nil {
				return err
			}
		}
		detail = c.Status
	case "mcp_key":
		if target.Status != "active" {
			return ErrDenied
		}
		if c.Enabled {
			// 重新开放只允许领取新凭据，绝不恢复可能泄露的旧 Key。
			_, err = tx.ExecContext(ctx, `UPDATE analytics_mcp_key SET enabled=1,key_prefix='' WHERE owner_user_id=? AND enabled=0`, id)
			detail = "enabled"
		} else {
			err = disablePersonalKey(ctx, tx, id)
			detail = "disabled"
		}
		if err != nil {
			return err
		}
	case "revoke":
		if err = revoke(ctx, tx, id, false); err != nil {
			return err
		}
	default:
		return ErrDenied
	}
	if err = audit(ctx, tx, by, c.Action, target.SSOUserID, detail); err != nil {
		return err
	}
	return tx.Commit()
}

// Preauthorize 按 SSO ID 提前建立已启用的普通账号；首次 SSO 登录会保留已分配权限并同步真实姓名和用户名。
func (s *Store) Preauthorize(ctx context.Context, actor User, req Preauth) (User, error) {
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	g := req.Grant
	if req.SSOUserID < 1 || utf8.RuneCountInString(req.DisplayName) > 191 {
		return User{}, ErrDenied
	}
	var featuresArg any
	if g.Role == SuperAdmin {
		return User{}, ErrDenied
	}
	if g.Features != nil {
		norm, ok := NormalizeFeatures(g.Features)
		if !ok {
			return User{}, ErrDenied
		}
		g.Features = norm
		g.Role = DeriveRoleFromFeatures(norm)
		raw, err := json.Marshal(norm)
		if err != nil {
			return User{}, err
		}
		featuresArg = string(raw)
	} else if g.Role != Operator && g.Role != Viewer {
		return User{}, ErrDenied
	} else {
		g.Features = LegacyFeaturesForRole(g.Role)
	}
	if !g.AllGames && len(g.AllowedGameIDs) == 0 {
		return User{}, ErrDenied
	}
	if !g.MaxLookbackDaysSet && g.MaxLookbackDays == nil {
		g.MaxLookbackDays = IntPtr(DefaultMaxLookbackDays)
	}
	if !ValidLookbackDays(g.MaxLookbackDays) || !ValidExpiresAt(g.ExpiresAt) || !validScopes(g.DataScopes) {
		return User{}, ErrDenied
	}
	if g.ExpiresAt != nil && IsDateExpired(g.ExpiresAt, time.Now()) {
		return User{}, ErrDenied
	}
	var scopes any
	if g.AllGames {
		g.AllowedGameIDs = []int64{}
		g.DataScopes = []DataScope{}
	} else if len(g.DataScopes) > 0 {
		for _, scope := range g.DataScopes {
			if !slices.Contains(g.AllowedGameIDs, scope.GameID) {
				return User{}, ErrDenied
			}
		}
		raw, err := json.Marshal(g.DataScopes)
		if err != nil {
			return User{}, err
		}
		scopes = string(raw)
	}
	var maxDaysArg any
	if g.MaxLookbackDays != nil {
		maxDaysArg = *g.MaxLookbackDays
	}
	var expiresArg any
	if g.ExpiresAt != nil {
		expiresArg = *g.ExpiresAt
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	admins, err := lockAdmins(ctx, tx)
	if err != nil {
		return User{}, err
	}
	if !slices.Contains(admins, actor.ID) {
		return User{}, ErrDenied
	}
	var existing User
	err = tx.QueryRowContext(ctx, `SELECT id,sso_user_id,username,display_name,role,status,sso_status FROM analytics_user WHERE sso_user_id=? FOR UPDATE`, req.SSOUserID).
		Scan(&existing.ID, &existing.SSOUserID, &existing.Username, &existing.Name, &existing.Role, &existing.Status, &existing.SSOStatus)
	if err == nil {
		return User{}, UserExistsError{User: existing}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return User{}, err
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO analytics_user (sso_user_id,username,display_name,avatar,role,status,sso_status,all_games,data_scopes_json,max_lookback_days,feature_permissions_json,expires_at,last_login_at) VALUES (?,'',?,'',?,'active','normal',?,?,?,?,?,NULL)`,
		req.SSOUserID, req.DisplayName, g.Role, g.AllGames, scopes, maxDaysArg, featuresArg, expiresArg)
	if err != nil {
		if check := tx.QueryRowContext(ctx, `SELECT id,sso_user_id,username,display_name,role,status,sso_status FROM analytics_user WHERE sso_user_id=?`, req.SSOUserID).
			Scan(&existing.ID, &existing.SSOUserID, &existing.Username, &existing.Name, &existing.Role, &existing.Status, &existing.SSOStatus); check == nil {
			return User{}, UserExistsError{User: existing}
		}
		return User{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return User{}, err
	}
	by := subject(actor.SSOUserID)
	for _, game := range g.AllowedGameIDs {
		if ScopeFor(g.DataScopes, game).Restricted() {
			continue
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO analytics_user_game (user_id,game_id,created_by) VALUES (?,?,?)`, id, game, by); err != nil {
			return User{}, err
		}
	}
	detail, _ := json.Marshal(struct {
		Name            string      `json:"name,omitempty"`
		Role            string      `json:"role"`
		Features        []string    `json:"features,omitempty"`
		AllGames        bool        `json:"all_games"`
		AllowedGameIDs  []int64     `json:"allowed_game_ids"`
		DataScopes      []DataScope `json:"data_scopes"`
		MaxLookbackDays *int        `json:"max_lookback_days"`
		ExpiresAt       *string     `json:"expires_at"`
	}{
		Name:            req.DisplayName,
		Role:            g.Role,
		Features:        g.Features,
		AllGames:        g.AllGames,
		AllowedGameIDs:  g.AllowedGameIDs,
		DataScopes:      g.DataScopes,
		MaxLookbackDays: g.MaxLookbackDays,
		ExpiresAt:       g.ExpiresAt,
	})
	if err = audit(ctx, tx, by, "preauth", req.SSOUserID, string(detail)); err != nil {
		return User{}, err
	}
	if err = tx.Commit(); err != nil {
		return User{}, err
	}
	users, err := s.Users(ctx, id)
	if err != nil {
		return User{}, err
	}
	if len(users) != 1 {
		return User{}, sql.ErrNoRows
	}
	return users[0], nil
}

// RevokePreauth 仅允许删除从未登录、未被 SSO 封禁且无会话/个人 Key 的预授权记录，用于清理误填的 SSO ID。
func (s *Store) RevokePreauth(ctx context.Context, actor User, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	admins, err := lockAdmins(ctx, tx)
	if err != nil {
		return err
	}
	if !slices.Contains(admins, actor.ID) {
		return ErrDenied
	}
	var target User
	var lastLogin sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT sso_user_id,display_name,role,status,sso_status,last_login_at FROM analytics_user WHERE id=? FOR UPDATE`, id).
		Scan(&target.SSOUserID, &target.Name, &target.Role, &target.Status, &target.SSOStatus, &lastLogin)
	if err != nil {
		return err
	}
	if target.SSOStatus != "normal" || target.Role == "" || target.Role == SuperAdmin {
		return ErrDenied
	}
	if lastLogin.Valid {
		return ErrPreauthLogged
	}
	var hasRelated bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM analytics_auth_session WHERE user_id=?) OR EXISTS(SELECT 1 FROM analytics_mcp_key WHERE owner_user_id=?)`, id, id).Scan(&hasRelated); err != nil {
		return err
	}
	if hasRelated {
		return ErrPreauthLogged
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM analytics_user_game WHERE user_id=?`, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM analytics_user WHERE id=?`, id); err != nil {
		return err
	}
	if err = audit(ctx, tx, subject(actor.SSOUserID), "preauth_revoke", target.SSOUserID, target.Name); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Audits(ctx context.Context) ([]Audit, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,actor,action,target_sso_id,detail,created_at FROM analytics_auth_audit ORDER BY id DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	logs := []Audit{}
	for rows.Next() {
		var a Audit
		var created time.Time
		if err = rows.Scan(&a.ID, &a.Actor, &a.Action, &a.TargetSSOID, &a.Detail, &created); err != nil {
			return nil, err
		}
		a.CreatedAt = created.UTC().Format(time.RFC3339)
		logs = append(logs, a)
	}
	return logs, rows.Err()
}
