// Package app 负责运营分析服务的依赖初始化与生命周期管理。
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"strings"

	"hitall.com/middle-platform/analytics-service/internal/api"
	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/ingest"
	"hitall.com/middle-platform/analytics-service/internal/mcpserver"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/monitor"
	"hitall.com/middle-platform/analytics-service/internal/notify"
	"hitall.com/middle-platform/analytics-service/internal/query"
	"hitall.com/middle-platform/analytics-service/internal/settings"
	"hitall.com/middle-platform/analytics-service/internal/sqlguard"
	"hitall.com/middle-platform/shared/bootstrap"
	"hitall.com/middle-platform/shared/logging"
)

func Run(configPath string) error {
	cfg, err := settings.Load(configPath)
	if err != nil {
		return err
	}
	if err := logging.Init("analytics-service", cfg.Log); err != nil {
		return fmt.Errorf("初始化日志失败: %w", err)
	}
	stopCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := bootstrap.OpenMySQL(bootstrap.MySQLConfig{
		DSN:             cfg.Database.DSN,
		MaxOpenConns:    cfg.Database.MaxOpenConns,
		MaxIdleConns:    cfg.Database.MaxIdleConns,
		ConnMaxLifetime: cfg.Database.ConnMaxLifetime,
	})
	if err != nil {
		return err
	}
	defer db.Close()

	initCtx, cancel := context.WithTimeout(stopCtx, 15*time.Second)
	defer cancel()
	if err := db.PingContext(initCtx); err != nil {
		return fmt.Errorf("连接只读配置中心 MySQL 失败: %w", err)
	}

	chClient, err := ch.Open(cfg.ClickHouse.DSN, cfg.ClickHouse.MaxOpenConns, cfg.ClickHouse.MaxIdleConns)
	if err != nil {
		return err
	}
	defer chClient.Close()
	if err := chClient.Ping(initCtx); err != nil {
		return fmt.Errorf("连接 ClickHouse 失败: %w", err)
	}
	if err := chClient.VerifySchema(initCtx); err != nil {
		return err
	}

	if cfg.OrderSync.Enabled {
		if err := ingest.VerifyOrderSource(initCtx, db); err != nil {
			return fmt.Errorf("MySQL 订单列检查失败，请确认 V0045__game_order_product.sql 已执行: %w", err)
		}
		if err := chClient.VerifyOrderTarget(initCtx); err != nil {
			return fmt.Errorf("ClickHouse 订单列检查失败，请确认 20261222_product_and_views.sql 已执行: %w", err)
		}
	}

	metaCache := meta.NewCache(db)
	if err := metaCache.Refresh(initCtx); err != nil {
		return fmt.Errorf("初始化游戏/渠道元数据缓存失败: %w", err)
	}

	querySvc := query.NewService(chClient, metaCache)

	var sqlExec sqlguard.SQLExecutor
	if dsn := strings.TrimSpace(cfg.ClickHouse.ReadOnlyDSN); dsn != "" {
		ro, err := ch.OpenReadOnly(dsn, max(2, cfg.ClickHouse.MaxOpenConns/2), 1)
		if err != nil {
			return fmt.Errorf("初始化 ClickHouse 只读连接失败: %w", err)
		}
		defer ro.Close()
		if err := ro.Ping(initCtx); err != nil {
			return fmt.Errorf("连接 ClickHouse 只读账号失败: %w", err)
		}
		if ro.Database() != chClient.Database() {
			return errors.New("ClickHouse 只读连接必须与主连接使用相同的分析库")
		}
		sqlExec, err = sqlguard.NewExecutor(initCtx, ro, 500)
		if err != nil {
			return fmt.Errorf("检查语义查询账号失败: %w", err)
		}
	}

	analyticsDB := db
	adbCfg, dedicatedAnalyticsDB := cfg.EffectiveAnalyticsDB()
	if dedicatedAnalyticsDB {
		adb, err := bootstrap.OpenMySQL(bootstrap.MySQLConfig{
			DSN:             adbCfg.DSN,
			MaxOpenConns:    adbCfg.MaxOpenConns,
			MaxIdleConns:    adbCfg.MaxIdleConns,
			ConnMaxLifetime: adbCfg.ConnMaxLifetime,
		})
		if err != nil {
			return fmt.Errorf("连接运营分析持久化 MySQL 失败: %w", err)
		}
		defer adb.Close()
		if err := adb.PingContext(initCtx); err != nil {
			return fmt.Errorf("校验运营分析持久化 MySQL 连通性失败: %w", err)
		}
		analyticsDB = adb
	}
	var users *auth.Store
	if cfg.Auth.Mode == "sso" {
		users = auth.NewStore(analyticsDB, cfg.Auth.SSO)
		if err := users.Check(initCtx); err != nil {
			return fmt.Errorf("初始化 SSO: %w", err)
		}
	}
	mcpStore := mcpserver.NewStore(analyticsDB, users)
	if dedicatedAnalyticsDB && (cfg.Monitor.Enabled || cfg.Auth.Mode == "sso") {
		rows, err := analyticsDB.QueryContext(initCtx, `SELECT r.region_id,r.server_group_id,e.region_id,e.server_group_id,e.env FROM analytics_monitor_rule r LEFT JOIN analytics_monitor_event e ON e.rule_id=r.id LIMIT 0`)
		if err != nil {
			return fmt.Errorf("请在运营分析库执行 db/ops_analytics/migrations/V0003__monitor_scope.sql: %w", err)
		}
		rows.Close()
		rows, err = analyticsDB.QueryContext(initCtx, `SELECT max_lookback_days FROM analytics_monitor_rule LIMIT 0`)
		if err != nil {
			return fmt.Errorf("请在运营分析库执行 db/ops_analytics/migrations/V0004__query_window.sql: %w", err)
		}
		rows.Close()
		rows, err = analyticsDB.QueryContext(initCtx, `SELECT notify_sso_user_ids_json, notify_extra_mobiles_json FROM analytics_monitor_rule LIMIT 0`)
		if err != nil {
			return fmt.Errorf("请在运营分析库执行 db/ops_analytics/migrations/V0007__monitor_direct_recipients.sql: %w", err)
		}
		rows.Close()
	}
	monStore := monitor.NewStore(analyticsDB)
	monEval := monitor.NewEvaluator(chClient, querySvc, metaCache, sqlExec)
	tickDur, _ := time.ParseDuration(cfg.Monitor.TickInterval)
	evalDur, _ := time.ParseDuration(cfg.Monitor.EvalTimeout)
	monEngine := monitor.NewEngine(monStore, monEval, metaCache, monitor.EngineConfig{
		Enabled:            cfg.Monitor.Enabled,
		TickInterval:       tickDur,
		EvalTimeout:        evalDur,
		MaxRulesPerGame:    cfg.Monitor.MaxRulesPerGame,
		MinIntervalSeconds: cfg.Monitor.MinIntervalSeconds,
		DashboardURL:       cfg.Monitor.DashboardURL,
	})
	feishuApp := notify.NewFeishuAppClient(notify.FeishuAppConfig{
		AppID:     cfg.Monitor.FeishuApp.AppID,
		AppSecret: cfg.Monitor.FeishuApp.AppSecret,
		BaseURL:   cfg.Monitor.FeishuApp.BaseURL,
	})
	monEngine.SetFeishuApp(feishuApp)
	if users != nil {
		monEngine.SetUserLookup(users)
	}
	mcpSvc := mcpserver.NewService(
		mcpserver.Config{Enabled: cfg.MCP.Enabled},
		mcpStore,
		querySvc,
		metaCache,
		sqlExec,
		monStore,
		monEval,
		monEngine,
	)

	natsConsumer := ingest.NewNATSConsumer(cfg.NATS, chClient)
	if err := natsConsumer.Init(initCtx); err != nil {
		return err
	}

	orderSyncer := ingest.NewOrderSyncer(db, chClient, metaCache, cfg.OrderSync)
	if cfg.OrderSync.Enabled {
		if err := orderSyncer.InitWatermark(initCtx); err != nil {
			return fmt.Errorf("初始化订单增量同步水位失败: %w", err)
		}
	}

	var authenticator auth.Authenticator
	if users != nil {
		authenticator = auth.NewSSO(cfg.Auth.SSO, users)
	} else {
		authenticator = auth.NewHMAC(cfg.Auth.AdminSecret)
	}
	mcpSvc.SetIngestStatusProvider(func() map[string]any {
		payload := map[string]any{"auth_mode": authenticator.Mode()}
		if natsConsumer != nil {
			payload["nats"] = natsConsumer.Stats()
		}
		if orderSyncer != nil {
			payload["order_sync"] = orderSyncer.Stats()
		}
		if metaCache != nil {
			payload["meta_cache"] = metaCache.Stats()
		}
		return payload
	})

	workerCtx, stopWorkers := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		metaCache.Run(workerCtx, 60*time.Second)
	}()
	go func() {
		defer wg.Done()
		natsConsumer.Run(workerCtx)
	}()
	go func() {
		defer wg.Done()
		orderSyncer.Run(workerCtx)
	}()
	go func() {
		defer wg.Done()
		monEngine.Run(workerCtx)
	}()

	health := bootstrap.NewHealthState()
	health.SetReady(true)
	server := &http.Server{
		Addr: cfg.Server.Address,
		Handler: logging.HTTP(cfg.Log, health.Middleware(api.Router(authenticator, api.StatusProvider{
			Users:           users,
			ConfigDB:        db,
			CH:              chClient,
			AuthMode:        authenticator.Mode(),
			NATSCons:        natsConsumer,
			OrderSync:       orderSyncer,
			MetaCache:       metaCache,
			Query:           querySvc,
			MCP:             mcpSvc,
			MCPStore:        mcpStore,
			Monitor:         monEngine,
			MonitorStore:    monStore,
			MonitorEval:     monEval,
		}))),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("Analytics Service 已启动",
			"address", cfg.Server.Address,
			"auth_mode", authenticator.Mode(),
			"nats_enabled", cfg.NATS.Enabled,
			"order_sync_enabled", cfg.OrderSync.Enabled,
			"dedicated_ro_ch", sqlExec != nil,
			"dedicated_analytics_db", dedicatedAnalyticsDB,
			"mcp_enabled", mcpSvc.Enabled(),
			"monitor_enabled", cfg.Monitor.Enabled,
		)
		errCh <- server.ListenAndServe()
	}()

	var listenErr error
	select {
	case <-stopCtx.Done():
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			listenErr = err
		}
	}

	health.SetReady(false)
	stop()
	slog.Info("Analytics Service 正在关闭")
	shutdownCtx, finish := context.WithTimeout(context.Background(), bootstrap.HTTPShutdownTimeout)
	defer finish()
	shutdownErr := server.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		shutdownErr = errors.Join(shutdownErr, server.Close())
	}
	stopWorkers()
	wg.Wait()
	if err := errors.Join(listenErr, shutdownErr); err != nil {
		return err
	}
	slog.Info("Analytics Service 已停止")
	return nil
}
