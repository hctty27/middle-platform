package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/go-sql-driver/mysql"
	"hitall.com/middle-platform/analytics-service/internal/notify"
)

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

func mapDBError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1146 {
		return ErrMonitorNotInitialized
	}
	return err
}

func MaskChannel(c NotifyChannel) NotifyChannel {
	c.HasSecret = strings.TrimSpace(c.SigningSecret) != ""
	c.SigningSecret = ""
	c.WebhookURL = notify.MaskWebhookURL(c.WebhookURL)
	return c
}

func (s *Store) ListChannels(ctx context.Context) ([]NotifyChannel, error) {
	if s == nil || s.db == nil {
		return nil, ErrMonitorNotInitialized
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, code, name, channel_type, webhook_url, signing_secret, enabled, description, created_at, updated_at
		FROM analytics_notify_channel
		ORDER BY id ASC`)
	if err != nil {
		return nil, mapDBError(err)
	}
	defer rows.Close()

	var out []NotifyChannel
	for rows.Next() {
		var c NotifyChannel
		var enabled int
		if err := rows.Scan(&c.ID, &c.Code, &c.Name, &c.ChannelType, &c.WebhookURL, &c.SigningSecret, &enabled, &c.Description, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.Enabled = enabled == 1
		c.HasSecret = strings.TrimSpace(c.SigningSecret) != ""
		out = append(out, c)
	}
	if out == nil {
		out = []NotifyChannel{}
	}
	return out, rows.Err()
}

func (s *Store) GetChannel(ctx context.Context, id uint64) (NotifyChannel, error) {
	if s == nil || s.db == nil {
		return NotifyChannel{}, ErrMonitorNotInitialized
	}
	var c NotifyChannel
	var enabled int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, code, name, channel_type, webhook_url, signing_secret, enabled, description, created_at, updated_at
		FROM analytics_notify_channel
		WHERE id = ?`, id).
		Scan(&c.ID, &c.Code, &c.Name, &c.ChannelType, &c.WebhookURL, &c.SigningSecret, &enabled, &c.Description, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return NotifyChannel{}, mapDBError(err)
	}
	c.Enabled = enabled == 1
	c.HasSecret = strings.TrimSpace(c.SigningSecret) != ""
	return c, nil
}

func (s *Store) GetChannelsByIDs(ctx context.Context, ids []uint64) ([]NotifyChannel, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	all, err := s.ListChannels(ctx)
	if err != nil {
		return nil, err
	}
	want := make(map[uint64]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	out := make([]NotifyChannel, 0, len(ids))
	for _, c := range all {
		if want[c.ID] && c.Enabled {
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *Store) CreateChannel(ctx context.Context, c NotifyChannel) (NotifyChannel, error) {
	if s == nil || s.db == nil {
		return NotifyChannel{}, ErrMonitorNotInitialized
	}
	c.Code = strings.TrimSpace(c.Code)
	c.Name = strings.TrimSpace(c.Name)
	c.WebhookURL = strings.TrimSpace(c.WebhookURL)
	c.SigningSecret = strings.TrimSpace(c.SigningSecret)
	c.Description = strings.TrimSpace(c.Description)
	if c.ChannelType == "" {
		c.ChannelType = "feishu_webhook"
	}
	if c.Code == "" || c.Name == "" {
		return NotifyChannel{}, badReq("渠道 code 与 name 不能为空")
	}
	if c.ChannelType == "feishu_webhook" {
		if err := notify.ValidateFeishuWebhookURL(c.WebhookURL); err != nil {
			return NotifyChannel{}, badReq(err.Error())
		}
	}
	enabled := 0
	if c.Enabled {
		enabled = 1
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO analytics_notify_channel (code, name, channel_type, webhook_url, signing_secret, enabled, description)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.Code, c.Name, c.ChannelType, c.WebhookURL, c.SigningSecret, enabled, c.Description)
	if err != nil {
		var mysqlErr *mysql.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
			return NotifyChannel{}, badReq("渠道别名 code 已存在")
		}
		return NotifyChannel{}, mapDBError(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return NotifyChannel{}, err
	}
	return s.GetChannel(ctx, uint64(id))
}

func (s *Store) UpdateChannel(ctx context.Context, id uint64, c NotifyChannel, keepWebhook, keepSecret bool) (NotifyChannel, error) {
	if s == nil || s.db == nil {
		return NotifyChannel{}, ErrMonitorNotInitialized
	}
	existing, err := s.GetChannel(ctx, id)
	if err != nil {
		return NotifyChannel{}, err
	}
	code := strings.TrimSpace(c.Code)
	if code == "" {
		code = existing.Code
	}
	name := strings.TrimSpace(c.Name)
	if name == "" {
		name = existing.Name
	}
	webhook := strings.TrimSpace(c.WebhookURL)
	if keepWebhook || webhook == "" {
		webhook = existing.WebhookURL
	} else if existing.ChannelType == "feishu_webhook" {
		if err := notify.ValidateFeishuWebhookURL(webhook); err != nil {
			return NotifyChannel{}, badReq(err.Error())
		}
	}
	secret := strings.TrimSpace(c.SigningSecret)
	if keepSecret {
		secret = existing.SigningSecret
	}
	enabled := 0
	if c.Enabled {
		enabled = 1
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE analytics_notify_channel
		SET code = ?, name = ?, webhook_url = ?, signing_secret = ?, enabled = ?, description = ?
		WHERE id = ?`,
		code, name, webhook, secret, enabled, strings.TrimSpace(c.Description), id)
	if err != nil {
		var mysqlErr *mysql.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
			return NotifyChannel{}, badReq("渠道别名 code 已存在")
		}
		return NotifyChannel{}, mapDBError(err)
	}
	return s.GetChannel(ctx, id)
}

func (s *Store) DeleteChannel(ctx context.Context, id uint64) error {
	if s == nil || s.db == nil {
		return ErrMonitorNotInitialized
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM analytics_notify_channel WHERE id = ?`, id)
	if err != nil {
		return mapDBError(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanRule(scanner interface{ Scan(...any) error }) (MonitorRule, error) {
	var r MonitorRule
	var chAppJSON, srvJSON, cfgJSON, notifyJSON string
	var notifyRecover, enabled int
	var mutedAt, lastEvalAt, lastFiredAt, lastNotifiedAt sql.NullTime
	var lastValue sql.NullFloat64
	err := scanner.Scan(
		&r.ID, &r.Name, &r.Description, &r.GameID, &r.Env,
		&chAppJSON, &srvJSON, &r.RuleType, &r.TemplateCode, &cfgJSON, &r.CustomSQL,
		&r.Comparator, &r.Threshold, &r.Severity, &r.IntervalSeconds,
		&r.ConsecutiveHits, &r.CooldownMinutes, &notifyRecover, &notifyJSON,
		&enabled, &mutedAt, &r.State, &r.ConsecutiveCount,
		&lastEvalAt, &lastValue, &r.LastSummary, &r.LastError,
		&lastFiredAt, &lastNotifiedAt, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return MonitorRule{}, err
	}
	r.NotifyOnRecover = notifyRecover == 1
	r.Enabled = enabled == 1
	r.ChannelAppIDs = []int64{}
	r.ServerIDs = []string{}
	r.NotifyChannelIDs = []uint64{}
	r.Config = map[string]any{}
	if chAppJSON != "" {
		_ = json.Unmarshal([]byte(chAppJSON), &r.ChannelAppIDs)
	}
	if srvJSON != "" {
		_ = json.Unmarshal([]byte(srvJSON), &r.ServerIDs)
	}
	if cfgJSON != "" {
		_ = json.Unmarshal([]byte(cfgJSON), &r.Config)
	}
	if notifyJSON != "" {
		_ = json.Unmarshal([]byte(notifyJSON), &r.NotifyChannelIDs)
	}
	if mutedAt.Valid {
		t := mutedAt.Time
		r.MutedUntil = &t
	}
	if lastEvalAt.Valid {
		t := lastEvalAt.Time
		r.LastEvalAt = &t
	}
	if lastValue.Valid {
		v := lastValue.Float64
		r.LastValue = &v
	}
	if lastFiredAt.Valid {
		t := lastFiredAt.Time
		r.LastFiredAt = &t
	}
	if lastNotifiedAt.Valid {
		t := lastNotifiedAt.Time
		r.LastNotifiedAt = &t
	}
	return r, nil
}

const ruleSelectCols = `
	id, name, description, game_id, env,
	channel_app_ids_json, server_ids_json, rule_type, template_code, config_json, custom_sql,
	comparator, threshold, severity, interval_seconds,
	consecutive_hits, cooldown_minutes, notify_on_recover, notify_channel_ids_json,
	enabled, muted_until, state, consecutive_count,
	last_eval_at, last_metric_value, last_summary, last_error,
	last_fired_at, last_notified_at, created_by, created_at, updated_at`

// GameScope 在 LIMIT 之前限制规则和事件范围。零值不授权任何游戏。
type GameScope struct {
	All bool
	IDs []int64
}

func gameFilter(gameID int64) GameScope {
	if gameID > 0 {
		return GameScope{IDs: []int64{gameID}}
	}
	return GameScope{All: true}
}

func (scope GameScope) conditions() ([]string, []any) {
	if scope.All {
		return nil, nil
	}
	if len(scope.IDs) == 0 {
		return []string{"1 = 0"}, nil
	}
	if len(scope.IDs) == 1 {
		return []string{"game_id = ?"}, []any{scope.IDs[0]}
	}
	args := make([]any, len(scope.IDs))
	for i, id := range scope.IDs {
		args[i] = id
	}
	return []string{"game_id IN (?" + strings.Repeat(",?", len(args)-1) + ")"}, args
}

func (s *Store) ListRules(ctx context.Context, gameID int64, onlyEnabled bool) ([]MonitorRule, error) {
	return s.ListRulesInScope(ctx, gameFilter(gameID), onlyEnabled)
}

func (s *Store) ListRulesInScope(ctx context.Context, scope GameScope, onlyEnabled bool) ([]MonitorRule, error) {
	if s == nil || s.db == nil {
		return nil, ErrMonitorNotInitialized
	}
	conds, args := scope.conditions()
	if onlyEnabled {
		conds = append(conds, "enabled = 1")
	}
	q := "SELECT " + ruleSelectCols + " FROM analytics_monitor_rule"
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY id DESC LIMIT 500"

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapDBError(err)
	}
	defer rows.Close()

	out := make([]MonitorRule, 0, 16)
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) CountEnabledRules(ctx context.Context, gameID int64) (int, error) {
	if s == nil || s.db == nil {
		return 0, ErrMonitorNotInitialized
	}
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM analytics_monitor_rule WHERE game_id = ? AND enabled = 1`, gameID).Scan(&n)
	return n, mapDBError(err)
}

func (s *Store) GetRule(ctx context.Context, id uint64) (MonitorRule, error) {
	if s == nil || s.db == nil {
		return MonitorRule{}, ErrMonitorNotInitialized
	}
	r, err := scanRule(s.db.QueryRowContext(ctx,
		"SELECT "+ruleSelectCols+" FROM analytics_monitor_rule WHERE id = ?", id))
	return r, mapDBError(err)
}

func (s *Store) CreateRule(ctx context.Context, r MonitorRule) (MonitorRule, error) {
	if s == nil || s.db == nil {
		return MonitorRule{}, ErrMonitorNotInitialized
	}
	chAppJSON, _ := json.Marshal(r.ChannelAppIDs)
	srvJSON, _ := json.Marshal(r.ServerIDs)
	cfgJSON, _ := json.Marshal(r.Config)
	notifyJSON, _ := json.Marshal(r.NotifyChannelIDs)
	notifyRecover := 0
	if r.NotifyOnRecover {
		notifyRecover = 1
	}
	enabled := 0
	if r.Enabled {
		enabled = 1
	}
	var muted any
	if r.MutedUntil != nil {
		muted = *r.MutedUntil
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO analytics_monitor_rule (
			name, description, game_id, env,
			channel_app_ids_json, server_ids_json, rule_type, template_code, config_json, custom_sql,
			comparator, threshold, severity, interval_seconds,
			consecutive_hits, cooldown_minutes, notify_on_recover, notify_channel_ids_json,
			enabled, muted_until, created_by
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Name, r.Description, r.GameID, r.Env,
		string(chAppJSON), string(srvJSON), r.RuleType, r.TemplateCode, string(cfgJSON), r.CustomSQL,
		r.Comparator, r.Threshold, r.Severity, r.IntervalSeconds,
		r.ConsecutiveHits, r.CooldownMinutes, notifyRecover, string(notifyJSON),
		enabled, muted, truncate(r.CreatedBy, 128),
	)
	if err != nil {
		return MonitorRule{}, mapDBError(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return MonitorRule{}, err
	}
	return s.getRuleInGame(ctx, uint64(id), r.GameID)
}

func (s *Store) getRuleInGame(ctx context.Context, id uint64, gameID int64) (MonitorRule, error) {
	if s == nil || s.db == nil {
		return MonitorRule{}, ErrMonitorNotInitialized
	}
	r, err := scanRule(s.db.QueryRowContext(ctx,
		"SELECT "+ruleSelectCols+" FROM analytics_monitor_rule WHERE id = ? AND game_id = ?", id, gameID))
	return r, mapDBError(err)
}

// UpdateRule 禁止改绑游戏，包括 MCP 在内的所有写入者都必须匹配原归属。
func (s *Store) UpdateRule(ctx context.Context, r MonitorRule) (MonitorRule, error) {
	if s == nil || s.db == nil {
		return MonitorRule{}, ErrMonitorNotInitialized
	}
	chAppJSON, _ := json.Marshal(r.ChannelAppIDs)
	srvJSON, _ := json.Marshal(r.ServerIDs)
	cfgJSON, _ := json.Marshal(r.Config)
	notifyJSON, _ := json.Marshal(r.NotifyChannelIDs)
	notifyRecover := 0
	if r.NotifyOnRecover {
		notifyRecover = 1
	}
	enabled := 0
	if r.Enabled {
		enabled = 1
	}
	var muted any
	if r.MutedUntil != nil {
		muted = *r.MutedUntil
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE analytics_monitor_rule SET
			name = ?, description = ?, env = ?,
			channel_app_ids_json = ?, server_ids_json = ?, rule_type = ?, template_code = ?, config_json = ?, custom_sql = ?,
			comparator = ?, threshold = ?, severity = ?, interval_seconds = ?,
			consecutive_hits = ?, cooldown_minutes = ?, notify_on_recover = ?, notify_channel_ids_json = ?,
			enabled = ?, muted_until = ?
		WHERE id = ? AND game_id = ?`,
		r.Name, r.Description, r.Env,
		string(chAppJSON), string(srvJSON), r.RuleType, r.TemplateCode, string(cfgJSON), r.CustomSQL,
		r.Comparator, r.Threshold, r.Severity, r.IntervalSeconds,
		r.ConsecutiveHits, r.CooldownMinutes, notifyRecover, string(notifyJSON),
		enabled, muted, r.ID, r.GameID,
	)
	if err != nil {
		return MonitorRule{}, mapDBError(err)
	}
	// 无变化的 UPDATE 也可能返回 0 行；按同一范围回读，不能退回仅按 ID 查找。
	return s.getRuleInGame(ctx, r.ID, r.GameID)
}

func (s *Store) UpdateRuleRuntimeState(ctx context.Context, r MonitorRule) error {
	if s == nil || s.db == nil {
		return ErrMonitorNotInitialized
	}
	var lastVal, lastEval, lastFired, lastNotified any
	if r.LastValue != nil {
		lastVal = *r.LastValue
	}
	if r.LastEvalAt != nil {
		lastEval = *r.LastEvalAt
	}
	if r.LastFiredAt != nil {
		lastFired = *r.LastFiredAt
	}
	if r.LastNotifiedAt != nil {
		lastNotified = *r.LastNotifiedAt
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE analytics_monitor_rule SET
			state = ?, consecutive_count = ?, last_eval_at = ?, last_metric_value = ?,
			last_summary = ?, last_error = ?, last_fired_at = ?, last_notified_at = ?
		WHERE id = ? AND game_id = ?`,
		r.State, r.ConsecutiveCount, lastEval, lastVal,
		truncate(r.LastSummary, 500), truncate(r.LastError, 500), lastFired, lastNotified, r.ID, r.GameID,
	)
	return mapDBError(err)
}

func (s *Store) RuleGameID(ctx context.Context, id uint64) (int64, error) {
	if s == nil || s.db == nil {
		return 0, ErrMonitorNotInitialized
	}
	var gameID int64
	err := s.db.QueryRowContext(ctx, `SELECT game_id FROM analytics_monitor_rule WHERE id = ?`, id).Scan(&gameID)
	return gameID, mapDBError(err)
}

func (s *Store) DeleteRule(ctx context.Context, id uint64) error {
	gameID, err := s.RuleGameID(ctx, id)
	if err != nil {
		return err
	}
	return s.DeleteRuleInGame(ctx, id, gameID)
}

func (s *Store) DeleteRuleInGame(ctx context.Context, id uint64, gameID int64) error {
	if s == nil || s.db == nil {
		return ErrMonitorNotInitialized
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM analytics_monitor_rule WHERE id = ? AND game_id = ?`, id, gameID)
	if err != nil {
		return mapDBError(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) InsertEvent(ctx context.Context, ev MonitorEvent) error {
	if s == nil || s.db == nil {
		return ErrMonitorNotInitialized
	}
	detailsJSON := "[]"
	if len(ev.Details) > 0 {
		if raw, err := json.Marshal(ev.Details); err == nil {
			detailsJSON = string(raw)
		}
	}
	var mv, th any
	if ev.MetricValue != nil {
		mv = *ev.MetricValue
	}
	if ev.Threshold != nil {
		th = *ev.Threshold
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO analytics_monitor_event (
			rule_id, rule_name, game_id, event_type, severity,
			metric_value, threshold, summary, detail_json, notify_status, notify_error
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.RuleID, truncate(ev.RuleName, 160), ev.GameID, ev.EventType, ev.Severity,
		mv, th, ev.Summary, detailsJSON, ev.NotifyStatus, truncate(ev.NotifyError, 500),
	)
	return mapDBError(err)
}

func (s *Store) ListEvents(ctx context.Context, gameID int64, ruleID uint64, limit int) ([]MonitorEvent, error) {
	return s.ListEventsInScope(ctx, gameFilter(gameID), ruleID, limit)
}

func (s *Store) ListEventsInScope(ctx context.Context, scope GameScope, ruleID uint64, limit int) ([]MonitorEvent, error) {
	if s == nil || s.db == nil {
		return nil, ErrMonitorNotInitialized
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	conds, args := scope.conditions()
	if ruleID > 0 {
		conds = append(conds, "rule_id = ?")
		args = append(args, ruleID)
	}
	q := `SELECT id, rule_id, rule_name, game_id, event_type, severity,
		metric_value, threshold, summary, detail_json, notify_status, notify_error, created_at
		FROM analytics_monitor_event`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += fmt.Sprintf(" ORDER BY id DESC LIMIT %d", limit)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapDBError(err)
	}
	defer rows.Close()

	out := make([]MonitorEvent, 0, 32)
	for rows.Next() {
		var ev MonitorEvent
		var mv, th sql.NullFloat64
		var detailStr string
		if err := rows.Scan(
			&ev.ID, &ev.RuleID, &ev.RuleName, &ev.GameID, &ev.EventType, &ev.Severity,
			&mv, &th, &ev.Summary, &detailStr, &ev.NotifyStatus, &ev.NotifyError, &ev.CreatedAt,
		); err != nil {
			return nil, err
		}
		// 旧事件可能存有 HTTP 客户端错误中的完整 Webhook，MCP 也会读取这里。
		if strings.Contains(ev.NotifyError, "://") {
			ev.NotifyError = "通知推送失败"
		}
		if mv.Valid {
			v := mv.Float64
			ev.MetricValue = &v
		}
		if th.Valid {
			v := th.Float64
			ev.Threshold = &v
		}
		ev.Details = []map[string]any{}
		if detailStr != "" {
			_ = json.Unmarshal([]byte(detailStr), &ev.Details)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}
