package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"hitall.com/middle-platform/analytics-service/internal/auth"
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

type channelTargetConfig struct {
	SSOUserIDs []int64 `json:"sso_user_ids,omitempty"`
}

func normalizeSSOUserIDs(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, badReq("飞书应用私聊渠道至少需要选择 1 位接收人")
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, badReq("接收人 SSO ID 必须为正整数")
		}
		out = append(out, id)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > 100 {
		return nil, badReq("单个通知渠道最多支持 100 位接收人")
	}
	return out, nil
}

func encodeTargetConfig(channelType string, ssoUserIDs []int64) (any, error) {
	if channelType != ChannelTypeFeishuApp {
		return nil, nil
	}
	ids, err := normalizeSSOUserIDs(ssoUserIDs)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(channelTargetConfig{SSOUserIDs: ids})
	if err != nil {
		return nil, err
	}
	return string(raw), nil
}

func decodeTargetConfig(channelType string, raw sql.NullString) []int64 {
	if channelType != ChannelTypeFeishuApp || !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return nil
	}
	var cfg channelTargetConfig
	if err := json.Unmarshal([]byte(raw.String), &cfg); err != nil {
		return nil
	}
	return cfg.SSOUserIDs
}

func MaskChannel(c NotifyChannel) NotifyChannel {
	if c.ChannelType == ChannelTypeFeishuApp {
		c.HasSecret = false
		c.SigningSecret = ""
		c.WebhookURL = ""
		return c
	}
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
		SELECT id, code, name, channel_type, webhook_url, signing_secret, target_config_json, enabled, description, created_at, updated_at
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
		var targetRaw sql.NullString
		if err := rows.Scan(&c.ID, &c.Code, &c.Name, &c.ChannelType, &c.WebhookURL, &c.SigningSecret, &targetRaw, &enabled, &c.Description, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.Enabled = enabled == 1
		c.HasSecret = c.ChannelType != ChannelTypeFeishuApp && strings.TrimSpace(c.SigningSecret) != ""
		c.SSOUserIDs = decodeTargetConfig(c.ChannelType, targetRaw)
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
	var targetRaw sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT id, code, name, channel_type, webhook_url, signing_secret, target_config_json, enabled, description, created_at, updated_at
		FROM analytics_notify_channel
		WHERE id = ?`, id).
		Scan(&c.ID, &c.Code, &c.Name, &c.ChannelType, &c.WebhookURL, &c.SigningSecret, &targetRaw, &enabled, &c.Description, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return NotifyChannel{}, mapDBError(err)
	}
	c.Enabled = enabled == 1
	c.HasSecret = c.ChannelType != ChannelTypeFeishuApp && strings.TrimSpace(c.SigningSecret) != ""
	c.SSOUserIDs = decodeTargetConfig(c.ChannelType, targetRaw)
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
		c.ChannelType = ChannelTypeFeishuWebhook
	}
	if c.Code == "" || c.Name == "" {
		return NotifyChannel{}, badReq("渠道 code 与 name 不能为空")
	}
	var targetConfig any
	var err error
	switch c.ChannelType {
	case ChannelTypeFeishuWebhook:
		if err = notify.ValidateFeishuWebhookURL(c.WebhookURL); err != nil {
			return NotifyChannel{}, badReq(err.Error())
		}
	case ChannelTypeFeishuApp:
		c.WebhookURL = ""
		c.SigningSecret = ""
		targetConfig, err = encodeTargetConfig(c.ChannelType, c.SSOUserIDs)
		if err != nil {
			return NotifyChannel{}, err
		}
	default:
		return NotifyChannel{}, badReq("不支持的渠道类型: " + c.ChannelType)
	}
	enabled := 0
	if c.Enabled {
		enabled = 1
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO analytics_notify_channel (code, name, channel_type, webhook_url, signing_secret, target_config_json, enabled, description)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		c.Code, c.Name, c.ChannelType, c.WebhookURL, c.SigningSecret, targetConfig, enabled, c.Description)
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
	secret := strings.TrimSpace(c.SigningSecret)
	var targetConfig any
	if existing.ChannelType == ChannelTypeFeishuApp {
		webhook = ""
		secret = ""
		targetConfig, err = encodeTargetConfig(existing.ChannelType, c.SSOUserIDs)
		if err != nil {
			return NotifyChannel{}, err
		}
	} else {
		if keepWebhook || webhook == "" {
			webhook = existing.WebhookURL
		} else if existing.ChannelType == ChannelTypeFeishuWebhook {
			if err := notify.ValidateFeishuWebhookURL(webhook); err != nil {
				return NotifyChannel{}, badReq(err.Error())
			}
		}
		if keepSecret {
			secret = existing.SigningSecret
		}
	}
	enabled := 0
	if c.Enabled {
		enabled = 1
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE analytics_notify_channel
		SET code = ?, name = ?, webhook_url = ?, signing_secret = ?, target_config_json = ?, enabled = ?, description = ?
		WHERE id = ?`,
		code, name, webhook, secret, targetConfig, enabled, strings.TrimSpace(c.Description), id)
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
	var maxLookback sql.NullInt64
	var mutedAt, lastEvalAt, lastFiredAt, lastNotifiedAt sql.NullTime
	var lastValue sql.NullFloat64
	err := scanner.Scan(
		&r.ID, &r.Name, &r.Description, &r.GameID, &r.RegionID, &r.ServerGroupID, &r.Env,
		&chAppJSON, &srvJSON, &r.RuleType, &r.TemplateCode, &cfgJSON, &r.CustomSQL, &maxLookback,
		&r.Comparator, &r.Threshold, &r.Severity, &r.IntervalSeconds,
		&r.ConsecutiveHits, &r.CooldownMinutes, &notifyRecover, &notifyJSON, &r.NotifySSOUserID,
		&enabled, &mutedAt, &r.State, &r.ConsecutiveCount,
		&lastEvalAt, &lastValue, &r.LastSummary, &r.LastError,
		&lastFiredAt, &lastNotifiedAt, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return MonitorRule{}, err
	}
	if maxLookback.Valid && maxLookback.Int64 > 0 {
		v := int(maxLookback.Int64)
		r.MaxLookbackDays = &v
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
	id, name, description, game_id, region_id, server_group_id, env,
	channel_app_ids_json, server_ids_json, rule_type, template_code, config_json, custom_sql, max_lookback_days,
	comparator, threshold, severity, interval_seconds,
	consecutive_hits, cooldown_minutes, notify_on_recover, notify_channel_ids_json, notify_sso_user_id,
	enabled, muted_until, state, consecutive_count,
	last_eval_at, last_metric_value, last_summary, last_error,
	last_fired_at, last_notified_at, created_by, created_at, updated_at`

// GameScope 在 LIMIT 之前限制规则和事件范围。零值不授权任何游戏。
type GameScope struct {
	Env            string
	All            bool
	IDs            []int64
	DataScopes     []auth.DataScope
	RegionIDs      []int64
	ServerGroupIDs []int64
	MinCreatedAt   *time.Time
}

func gameFilter(gameID int64) GameScope {
	if gameID > 0 {
		return GameScope{IDs: []int64{gameID}}
	}
	return GameScope{All: true}
}

func (scope GameScope) allows(gameID, regionID, groupID int64) bool {
	return (scope.All || slices.Contains(scope.IDs, gameID)) &&
		auth.ScopeFor(scope.DataScopes, gameID).Allows(regionID, groupID) &&
		(len(scope.RegionIDs) == 0 || slices.Contains(scope.RegionIDs, regionID)) &&
		(len(scope.ServerGroupIDs) == 0 || slices.Contains(scope.ServerGroupIDs, groupID))
}

func (scope GameScope) conditions() ([]string, []any) {
	var conds []string
	var args []any
	match := func(column string, ids []int64) string {
		for _, id := range ids {
			args = append(args, id)
		}
		if len(ids) == 1 {
			return column + " = ?"
		}
		return column + " IN (?" + strings.Repeat(",?", len(ids)-1) + ")"
	}
	if !scope.All {
		if len(scope.IDs) == 0 {
			return []string{"1 = 0"}, nil
		}
		conds = append(conds, match("game_id", scope.IDs))
	}
	// 每条授权仅约束对应游戏，内部大区和服组取并集；前端筛选只能再缩小范围。
	for _, data := range scope.DataScopes {
		if !data.Restricted() || (!scope.All && !slices.Contains(scope.IDs, data.GameID)) {
			continue
		}
		alternatives := []string{"game_id <> ?"}
		args = append(args, data.GameID)
		if len(data.RegionIDs) > 0 {
			alternatives = append(alternatives, match("region_id", data.RegionIDs))
		}
		if len(data.ServerGroupIDs) > 0 {
			alternatives = append(alternatives, "(region_id > 0 AND "+match("server_group_id", data.ServerGroupIDs)+")")
		}
		conds = append(conds, "("+strings.Join(alternatives, " OR ")+")")
	}
	if len(scope.RegionIDs) > 0 {
		conds = append(conds, match("region_id", scope.RegionIDs))
	}
	if len(scope.ServerGroupIDs) > 0 {
		conds = append(conds, match("server_group_id", scope.ServerGroupIDs))
	}
	// 混合环境和未留存环境的历史记录只在包含测试服时展示。
	if scope.Env == "prod" || scope.Env == "test" {
		conds = append(conds, "env = ?")
		args = append(args, scope.Env)
	}
	return conds, args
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
		if scope.allows(r.GameID, r.RegionID, r.ServerGroupID) {
			out = append(out, r)
		}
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
	if err := r.validateBinding(); err != nil {
		return MonitorRule{}, err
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
	var muted, maxLookback any
	if r.MutedUntil != nil {
		muted = *r.MutedUntil
	}
	if r.MaxLookbackDays != nil && *r.MaxLookbackDays > 0 {
		maxLookback = *r.MaxLookbackDays
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO analytics_monitor_rule (
			name, description, game_id, region_id, server_group_id, env,
			channel_app_ids_json, server_ids_json, rule_type, template_code, config_json, custom_sql, max_lookback_days,
			comparator, threshold, severity, interval_seconds,
			consecutive_hits, cooldown_minutes, notify_on_recover, notify_channel_ids_json, notify_sso_user_id,
			enabled, muted_until, created_by
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Name, r.Description, r.GameID, r.RegionID, r.ServerGroupID, r.Env,
		string(chAppJSON), string(srvJSON), r.RuleType, r.TemplateCode, string(cfgJSON), r.CustomSQL, maxLookback,
		r.Comparator, r.Threshold, r.Severity, r.IntervalSeconds,
		r.ConsecutiveHits, r.CooldownMinutes, notifyRecover, string(notifyJSON), r.NotifySSOUserID,
		enabled, muted, truncate(r.CreatedBy, 128),
	)
	if err != nil {
		return MonitorRule{}, mapDBError(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return MonitorRule{}, err
	}
	r.ID = uint64(id)
	return s.getBoundRule(ctx, r)
}

const ruleBindingWhere = " WHERE id = ? AND game_id = ? AND region_id = ? AND server_group_id = ?"

func (s *Store) getBoundRule(ctx context.Context, binding MonitorRule) (MonitorRule, error) {
	if s == nil || s.db == nil {
		return MonitorRule{}, ErrMonitorNotInitialized
	}
	r, err := scanRule(s.db.QueryRowContext(ctx,
		"SELECT "+ruleSelectCols+" FROM analytics_monitor_rule"+ruleBindingWhere,
		binding.ID, binding.GameID, binding.RegionID, binding.ServerGroupID))
	return r, mapDBError(err)
}

// UpdateRule 禁止改绑游戏、大区或服组，包括 MCP 在内的所有写入者都必须匹配原归属。
func (s *Store) UpdateRule(ctx context.Context, r MonitorRule) (MonitorRule, error) {
	if s == nil || s.db == nil {
		return MonitorRule{}, ErrMonitorNotInitialized
	}
	if err := r.validateBinding(); err != nil {
		return MonitorRule{}, err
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
	var muted, maxLookback any
	if r.MutedUntil != nil {
		muted = *r.MutedUntil
	}
	if r.MaxLookbackDays != nil && *r.MaxLookbackDays > 0 {
		maxLookback = *r.MaxLookbackDays
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE analytics_monitor_rule SET
			name = ?, description = ?, env = ?,
			channel_app_ids_json = ?, server_ids_json = ?, rule_type = ?, template_code = ?, config_json = ?, custom_sql = ?, max_lookback_days = ?,
			comparator = ?, threshold = ?, severity = ?, interval_seconds = ?,
			consecutive_hits = ?, cooldown_minutes = ?, notify_on_recover = ?, notify_channel_ids_json = ?, notify_sso_user_id = ?,
			enabled = ?, muted_until = ?`+ruleBindingWhere,
		r.Name, r.Description, r.Env,
		string(chAppJSON), string(srvJSON), r.RuleType, r.TemplateCode, string(cfgJSON), r.CustomSQL, maxLookback,
		r.Comparator, r.Threshold, r.Severity, r.IntervalSeconds,
		r.ConsecutiveHits, r.CooldownMinutes, notifyRecover, string(notifyJSON), r.NotifySSOUserID,
		enabled, muted, r.ID, r.GameID, r.RegionID, r.ServerGroupID,
	)
	if err != nil {
		return MonitorRule{}, mapDBError(err)
	}
	// 无变化的 UPDATE 也可能返回 0 行；按同一范围回读，不能退回仅按 ID 查找。
	return s.getBoundRule(ctx, r)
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
			last_summary = ?, last_error = ?, last_fired_at = ?, last_notified_at = ?`+ruleBindingWhere,
		r.State, r.ConsecutiveCount, lastEval, lastVal,
		truncate(r.LastSummary, 500), truncate(r.LastError, 500), lastFired, lastNotified, r.ID, r.GameID, r.RegionID, r.ServerGroupID,
	)
	return mapDBError(err)
}

// RuleBinding 仅加载鉴权需要的归属字段，不读取未授权规则的 SQL 和运行结果。
func (s *Store) RuleBinding(ctx context.Context, id uint64) (MonitorRule, error) {
	if s == nil || s.db == nil {
		return MonitorRule{}, ErrMonitorNotInitialized
	}
	r := MonitorRule{ID: id}
	err := s.db.QueryRowContext(ctx, `SELECT game_id, region_id, server_group_id FROM analytics_monitor_rule WHERE id = ?`, id).
		Scan(&r.GameID, &r.RegionID, &r.ServerGroupID)
	return r, mapDBError(err)
}

func (s *Store) DeleteRuleInScope(ctx context.Context, r MonitorRule) error {
	if s == nil || s.db == nil {
		return ErrMonitorNotInitialized
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM analytics_monitor_rule`+ruleBindingWhere,
		r.ID, r.GameID, r.RegionID, r.ServerGroupID)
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
			rule_id, rule_name, game_id, region_id, server_group_id, env, event_type, severity,
			metric_value, threshold, summary, detail_json, notify_status, notify_error
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.RuleID, truncate(ev.RuleName, 160), ev.GameID, ev.RegionID, ev.ServerGroupID, ev.Env, ev.EventType, ev.Severity,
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
	if scope.MinCreatedAt != nil {
		conds = append(conds, "created_at >= ?")
		args = append(args, *scope.MinCreatedAt)
	}
	if ruleID > 0 {
		conds = append(conds, "rule_id = ?")
		args = append(args, ruleID)
	}
	q := `SELECT id, rule_id, rule_name, game_id, region_id, server_group_id, env, event_type, severity,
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
			&ev.ID, &ev.RuleID, &ev.RuleName, &ev.GameID, &ev.RegionID, &ev.ServerGroupID, &ev.Env, &ev.EventType, &ev.Severity,
			&mv, &th, &ev.Summary, &detailStr, &ev.NotifyStatus, &ev.NotifyError, &ev.CreatedAt,
		); err != nil {
			return nil, err
		}
		if !scope.allows(ev.GameID, ev.RegionID, ev.ServerGroupID) {
			continue
		}
		if scope.MinCreatedAt != nil && ev.CreatedAt.Before(*scope.MinCreatedAt) {
			continue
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
