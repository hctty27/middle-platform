package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"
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
	var currentDays sql.NullInt64
	if err = tx.QueryRowContext(ctx, `SELECT sso_user_id,role,status,sso_status,data_scopes_json IS NOT NULL,max_lookback_days FROM analytics_user WHERE id=? FOR UPDATE`, id).Scan(&target.SSOUserID, &target.Role, &target.Status, &target.SSOStatus, &partial, &currentDays); err != nil {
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
		if !validRole(g.Role) || (g.Role != SuperAdmin && !g.AllGames && len(g.AllowedGameIDs) == 0) {
			return ErrDenied
		}
		if last && g.Role != SuperAdmin {
			return ErrLastAdmin
		}
		if g.Role == SuperAdmin {
			g.AllGames = true
			g.MaxLookbackDays = nil
		} else {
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
		if _, err = tx.ExecContext(ctx, `UPDATE analytics_user SET role=?,all_games=?,data_scopes_json=?,max_lookback_days=?,status=IF(status='pending','active',status) WHERE id=?`, g.Role, g.AllGames, scopes, maxDaysArg, id); err != nil {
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
		if target.Role == SuperAdmin && g.Role != SuperAdmin {
			if _, err = tx.ExecContext(ctx, `UPDATE analytics_mcp_key SET enabled=0 WHERE created_by=? AND owner_user_id IS NULL`, subject(target.SSOUserID)); err != nil {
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
			if err = revoke(ctx, tx, id, target.SSOUserID, true); err != nil {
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
		if err = revoke(ctx, tx, id, target.SSOUserID, false); err != nil {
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
