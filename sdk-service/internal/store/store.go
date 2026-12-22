// Package store 只读查询 config_center 权威数据库，不进行数据库迁移。
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"hitall.com/middle-platform/sdk-service/internal/adapter"
	"hitall.com/middle-platform/sdk-service/internal/model"
	archivepolicy "hitall.com/middle-platform/shared/eventarchive"
)

// Store 只读访问配置中心数据库，为各业务服务提供环境绑定与路由信息。
type Store struct{ db *sql.DB }

// New 使用外部提供的数据库连接池创建只读路由存储。
func New(db *sql.DB) *Store { return &Store{db: db} }

// 出站和通用路由共用环境绑定和服务开关条件。
const routeBinding = `
FROM sdk_channel_app a
JOIN config_node g ON g.id=a.game_id
    AND g.node_type='game' AND g.status=1
LEFT JOIN sdk_node_config gs ON gs.node_id=g.id
JOIN config_node sg ON sg.id=CASE ?
    WHEN 'prod' THEN a.prod_server_group_id
    WHEN 'test' THEN a.test_server_group_id
    ELSE NULL END
    AND sg.node_type='server_group' AND sg.game_id=a.game_id AND sg.status=1
JOIN config_node r ON r.id=sg.region_id
    AND r.node_type='region' AND r.game_id=a.game_id
    AND r.status=1 AND r.env_type=?`

const routeSwitches = `
LEFT JOIN sdk_service sv ON sv.code=?
LEFT JOIN sdk_service_channel ch ON ch.service_id=sv.id
    AND ch.channel_app_id=a.id AND ch.env=?
WHERE a.code=? AND a.status=1`

const routeQuery = `
SELECT a.config, g.code, COALESCE(gs.config, JSON_OBJECT()), COALESCE(rs.config, JSON_OBJECT()),
    COALESCE(sv.enabled, 0), COALESCE(ch.enabled, 0)` + routeBinding + `
LEFT JOIN sdk_node_config rs ON rs.node_id=r.id` + routeSwitches

const outboundRouteQuery = `
SELECT a.config, a.id, a.game_id, COALESCE(gs.config, JSON_OBJECT()),
    COALESCE(sv.enabled, 0), COALESCE(ch.enabled, 0)` + routeBinding + routeSwitches

// VerifySchema 检查服务所需的表结构和服务目录是否已初始化。
// 缺少必要服务时明确报错，不在启动阶段自动执行数据库迁移。
func (s *Store) VerifySchema(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, routeQuery+" LIMIT 0", "prod", "prod", "role_query", "prod", "__probe__")
	if err != nil {
		return fmt.Errorf("核验功能依赖的数据库结构不完整: %w", err)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, entry := range []struct{ code, script string }{
		{"user_check", "V0015__restore_user_check_service.sql"},
		{"role_query", "add_sdk_role_query.sql"},
		{"server_query", "add_sdk_server_query.sql"},
		{"role_control", "add_sdk_role_control.sql"},
		{"event_report", "add_sdk_services.sql"},
		{"subscribe_message", "add_sdk_subscribe_message.sql"},
	} {
		var id int64
		err = s.db.QueryRowContext(ctx, "SELECT id FROM sdk_service WHERE code=?", entry.code).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("未安装 %s 服务目录，请先手动执行 %s", entry.code, entry.script)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Lookup 查询用户核验的渠道环境、密钥和开关。
func (s *Store) Lookup(ctx context.Context, appID, env string) (model.Target, error) {
	if env != "prod" && env != "test" {
		return model.Target{}, model.ErrNotFound
	}
	const query = `
SELECT a.config, g.code, COALESCE(gs.config, JSON_OBJECT()), sv.enabled, COALESCE(ch.enabled, 0)
FROM sdk_channel_app a
JOIN config_node g ON g.id=a.game_id AND g.node_type='game' AND g.status=1
LEFT JOIN sdk_node_config gs ON gs.node_id=g.id
JOIN config_node sg ON sg.id=CASE ?
    WHEN 'prod' THEN a.prod_server_group_id
    WHEN 'test' THEN a.test_server_group_id
    ELSE NULL END
    AND sg.node_type='server_group' AND sg.game_id=a.game_id AND sg.status=1
JOIN config_node r ON r.id=sg.region_id
    AND r.node_type='region' AND r.game_id=a.game_id AND r.status=1 AND r.env_type=?
LEFT JOIN sdk_service sv ON sv.code='user_check'
LEFT JOIN sdk_service_channel ch ON ch.service_id=sv.id AND ch.channel_app_id=a.id AND ch.env=?
WHERE a.code=? AND a.status=1`
	var appJSON, gameJSON []byte
	var gameCode string
	var globalEnabled sql.NullInt64
	var channelEnabled int
	err := s.db.QueryRowContext(ctx, query, env, env, env, appID).Scan(&appJSON, &gameCode, &gameJSON, &globalEnabled, &channelEnabled)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Target{}, model.ErrNotFound
	}
	if err != nil {
		return model.Target{}, fmt.Errorf("查询用户核验渠道配置失败: %w", err)
	}
	if !globalEnabled.Valid || (globalEnabled.Int64 != 0 && globalEnabled.Int64 != 1) || (channelEnabled != 0 && channelEnabled != 1) {
		return model.Target{}, model.ErrInvalidConfig
	}
	var app struct {
		AppSecret string `json:"appSecret"`
	}
	var game struct {
		GameSecret string `json:"gameSecret"`
	}
	skip := globalEnabled.Int64 == 0 || channelEnabled == 0
	if json.Unmarshal(appJSON, &app) != nil || json.Unmarshal(gameJSON, &game) != nil ||
		(!skip && strings.TrimSpace(app.AppSecret) == "") || strings.TrimSpace(game.GameSecret) == "" {
		return model.Target{}, model.ErrInvalidConfig
	}
	return model.Target{AppID: appID, Env: env, GameCode: gameCode, AppSecret: app.AppSecret, GameSecret: game.GameSecret,
		SkipUserCheck: skip}, nil
}

// LookupService 按渠道 AppID、环境和服务代码查询启用状态、密钥与转发地址。
// 不回退到其他环境，防止跨环境读取密钥和业务路由。
func (s *Store) LookupService(ctx context.Context, appID, env, serviceCode string) (model.Target, error) {
	if serviceCode != "role_query" && serviceCode != "server_query" && serviceCode != "role_control" &&
		serviceCode != "event_report" && serviceCode != "subscribe_message" {
		return model.Target{}, model.ErrInvalidConfig
	}
	if env != "prod" && env != "test" {
		return model.Target{}, model.ErrNotFound
	}
	if serviceCode == "event_report" || serviceCode == "subscribe_message" {
		return s.lookupOutboundRoute(ctx, appID, env, serviceCode)
	}
	var appJSON, gameJSON, regionJSON []byte
	var gameCode string
	var globalEnabled, channelEnabled int
	err := s.db.QueryRowContext(ctx, routeQuery, env, env, serviceCode, env, appID).Scan(
		&appJSON, &gameCode, &gameJSON, &regionJSON, &globalEnabled, &channelEnabled,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Target{}, model.ErrNotFound
	}
	if err != nil {
		return model.Target{}, fmt.Errorf("查询 SDK 服务路由失败: %w", err)
	}
	if globalEnabled != 1 || channelEnabled != 1 {
		return model.Target{}, model.ErrDisabled
	}

	var app struct {
		AppSecret string `json:"appSecret"`
	}
	var game struct {
		GameSecret      string            `json:"gameSecret"`
		ServiceAdapters map[string]string `json:"serviceAdapters"`
	}
	var region struct {
		RoleQueryURL   string `json:"roleQueryUrl"`
		ServerQueryURL string `json:"serverQueryUrl"`
		RoleControlURL string `json:"roleControlUrl"`
	}
	if json.Unmarshal(appJSON, &app) != nil || json.Unmarshal(gameJSON, &game) != nil ||
		json.Unmarshal(regionJSON, &region) != nil {
		return model.Target{}, model.ErrInvalidConfig
	}
	if strings.TrimSpace(app.AppSecret) == "" || strings.TrimSpace(game.GameSecret) == "" {
		return model.Target{}, model.ErrInvalidConfig
	}
	adapterName := adapter.NameForService(game.ServiceAdapters, serviceCode)
	result := model.Target{
		AppID: appID, Env: env, GameCode: gameCode,
		AdapterName: adapterName, AppSecret: app.AppSecret, GameSecret: game.GameSecret,
	}
	var targetURL string
	switch serviceCode {
	case "role_query":
		targetURL = strings.TrimSpace(region.RoleQueryURL)
	case "server_query":
		targetURL = strings.TrimSpace(region.ServerQueryURL)
	case "role_control":
		targetURL = strings.TrimSpace(region.RoleControlURL)
	}
	u, err := url.Parse(targetURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
		return model.Target{}, model.ErrInvalidConfig
	}
	switch serviceCode {
	case "role_query":
		result.RoleQueryURL = targetURL
	case "server_query":
		result.ServerQueryURL = targetURL
	case "role_control":
		result.RoleControlURL = targetURL
	}
	return result, nil
}

func (s *Store) lookupOutboundRoute(ctx context.Context, appID, env, serviceCode string) (model.Target, error) {
	var appJSON, gameJSON []byte
	var channelAppID, gameID int64
	var globalEnabled, channelEnabled int
	err := s.db.QueryRowContext(ctx, outboundRouteQuery, env, env, serviceCode, env, appID).Scan(
		&appJSON, &channelAppID, &gameID, &gameJSON, &globalEnabled, &channelEnabled,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Target{}, model.ErrNotFound
	}
	if err != nil {
		return model.Target{}, fmt.Errorf("查询 SDK 服务路由失败: %w", err)
	}
	if (globalEnabled!=0 && globalEnabled!=1)||(channelEnabled!=0 && channelEnabled!=1) {return model.Target{},model.ErrInvalidConfig}
	platformDisabled := globalEnabled != 1 || channelEnabled != 1
	if platformDisabled && serviceCode!="event_report" { return model.Target{},model.ErrDisabled }

	var app struct {
		AppSecret          string          `json:"appSecret"`
		EventReportChannel json.RawMessage `json:"eventReportChannel"`
		EventArchive json.RawMessage `json:"eventArchive"`
	}
	var game struct {
		GameSecret string `json:"gameSecret"`
	}
	if json.Unmarshal(appJSON, &app) != nil || json.Unmarshal(gameJSON, &game) != nil ||
		strings.TrimSpace(game.GameSecret) == "" {
		return model.Target{}, model.ErrInvalidConfig
	}
	// The stored eventReportChannel key is shared by chat and role events. Invalid or
	// absent values must not disrupt unrelated events or subscription messages.
	var policy archivepolicy.Policy
	if serviceCode=="event_report" {
		policy,err=archivepolicy.Parse(app.EventArchive)
		if err!=nil {return model.Target{},model.ErrInvalidConfig}
	}
	if platformDisabled && !policy.Enabled {return model.Target{},model.ErrDisabled}
	var eventReportChannel string
	_ = json.Unmarshal(app.EventReportChannel, &eventReportChannel)
	// Archive-only delivery must not depend on a platform callback secret.
	platformUnavailable := platformDisabled
	if serviceCode == "event_report" && policy.Enabled && strings.TrimSpace(app.AppSecret) == "" {
		platformUnavailable = true
	}
	if !platformUnavailable && strings.TrimSpace(app.AppSecret)=="" {return model.Target{},model.ErrInvalidConfig}
	return model.Target{GameID: gameID, AppID: appID, Env: env, ChannelAppID: channelAppID, EventArchive: policy, PlatformDisabled: platformUnavailable, AppSecret: app.AppSecret, GameSecret: game.GameSecret, EventReportChannel: eventReportChannel}, nil
}


// serverEventRouteQuery resolves the game/region/server-group path and all channel apps
// bound to the server group for the region's configured environment.
const serverEventRouteQuery = `
SELECT g.id, r.id, sg.id, g.status, r.status, sg.status, r.env_type, COALESCE(gs.config, JSON_OBJECT()),
    a.id, a.code, a.status, a.config, COALESCE(sv.enabled, 0), COALESCE(ch.enabled, 0)
FROM config_node g
JOIN config_node r ON r.node_type='region' AND r.game_id=g.id AND r.code=?
JOIN config_node sg ON sg.node_type='server_group' AND sg.region_id=r.id AND sg.game_id=g.id AND sg.code=?
LEFT JOIN sdk_node_config gs ON gs.node_id=g.id
LEFT JOIN sdk_channel_app a ON a.game_id=g.id
    AND CASE r.env_type
        WHEN 'prod' THEN a.prod_server_group_id
        WHEN 'test' THEN a.test_server_group_id
        ELSE NULL
    END=sg.id
LEFT JOIN sdk_service sv ON sv.code='event_report'
LEFT JOIN sdk_service_channel ch ON ch.service_id=sv.id
    AND ch.channel_app_id=a.id AND ch.env=r.env_type
WHERE g.node_type='game' AND g.code=?
ORDER BY a.id`

// LookupServerEvent resolves a game-level server event without an environment path parameter.
// The region's env_type determines which channel-app server-group binding is selected.
func (s *Store) LookupServerEvent(ctx context.Context, gameCode, regionCode, serverGroupCode string) (model.ServerEventRoute, error) {
	rows, err := s.db.QueryContext(ctx, serverEventRouteQuery, regionCode, serverGroupCode, gameCode)
	if err != nil {
		return model.ServerEventRoute{}, fmt.Errorf("查询区服事件路由失败: %w", err)
	}
	defer rows.Close()

	var route model.ServerEventRoute
	var initialized bool
	for rows.Next() {
		var gameID, regionID, serverGroupID int64
		var gameStatus, regionStatus, groupStatus int
		var env sql.NullString
		var gameJSON []byte
		var appID, appStatus sql.NullInt64
		var appCode sql.NullString
		var appJSON []byte
		var globalEnabled, channelEnabled int
		if err := rows.Scan(&gameID, &regionID, &serverGroupID, &gameStatus, &regionStatus, &groupStatus, &env, &gameJSON,
			&appID, &appCode, &appStatus, &appJSON, &globalEnabled, &channelEnabled); err != nil {
			return model.ServerEventRoute{}, err
		}
		if !initialized {
			initialized = true
			if gameStatus != 1 || regionStatus != 1 || groupStatus != 1 {
				return model.ServerEventRoute{}, model.ErrDisabled
			}
			if !env.Valid || (env.String != "prod" && env.String != "test") {
				return model.ServerEventRoute{}, model.ErrInvalidConfig
			}
			var game struct {
				GameSecret string `json:"gameSecret"`
			}
			if json.Unmarshal(gameJSON, &game) != nil || strings.TrimSpace(game.GameSecret) == "" {
				return model.ServerEventRoute{}, model.ErrInvalidConfig
			}
			route.GameID, route.RegionID, route.ServerGroupID = gameID, regionID, serverGroupID
			route.Env, route.GameSecret = env.String, game.GameSecret
		}
		if !appID.Valid {
			continue
		}
		target := model.ServerEventTarget{
			ChannelAppID: appID.Int64,
			AppCode: appCode.String, AppStatus: int(appStatus.Int64),
			GlobalEnabled: globalEnabled, ChannelEnabled: channelEnabled,
		}
		var app struct {
			AppSecret          string `json:"appSecret"`
			EventReportChannel string `json:"eventReportChannel"`
			EventArchive json.RawMessage `json:"eventArchive"`
		}
		if appStatus.Valid && appCode.Valid && strings.TrimSpace(appCode.String) != "" &&
			json.Unmarshal(appJSON, &app) == nil {
			policy, policyErr := archivepolicy.Parse(app.EventArchive)
			target.EventArchive = policy
			target.ConfigValid = policyErr == nil
			target.AppSecret = app.AppSecret
			target.EventReportChannel = app.EventReportChannel
		}
		route.Targets = append(route.Targets, target)
	}
	if err := rows.Err(); err != nil {
		return model.ServerEventRoute{}, fmt.Errorf("读取区服事件路由失败: %w", err)
	}
	if !initialized {
		return model.ServerEventRoute{}, model.ErrNotFound
	}
	return route, nil
}
