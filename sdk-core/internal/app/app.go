// Package app 负责 SDK Core 依赖初始化、业务组装和服务生命周期。
package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"hitall.com/middle-platform/sdk-core/internal/api"
	"hitall.com/middle-platform/sdk-core/internal/notify"
	"hitall.com/middle-platform/sdk-core/internal/service"
	"hitall.com/middle-platform/sdk-core/internal/settings"
	"hitall.com/middle-platform/sdk-core/internal/store"
	"hitall.com/middle-platform/shared/bootstrap"
	"hitall.com/middle-platform/shared/logging"
)

func openDB(cfg settings.Database) (*sql.DB, error) {
	return bootstrap.OpenMySQL(bootstrap.MySQLConfig{
		DSN:             cfg.DSN,
		MaxOpenConns:    cfg.MaxOpenConns,
		MaxIdleConns:    cfg.MaxIdleConns,
		ConnMaxLifetime: cfg.ConnMaxLifetime,
	})
}

// Run 加载指定配置，组装订单服务并启动 HTTP 服务。
func Run(configPath string) error {
	cfg, err := settings.Load(configPath)
	if err != nil {
		return err
	}
	if err := logging.Init("sdk-core", cfg.Log); err != nil {
		return fmt.Errorf("初始化日志失败: %w", err)
	}
	stopCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := openDB(cfg.Database)
	if err != nil {
		return err
	}
	defer db.Close()
	stopDiagnostics, err := bootstrap.StartLoadDiagnostics(db)
	if err != nil {
		return err
	}
	defer stopDiagnostics()

	initCtx, cancel := context.WithTimeout(stopCtx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(initCtx); err != nil {
		return fmt.Errorf("连接配置中心数据库失败: %w", err)
	}

	repository := store.NewStore(db)
	if err := repository.VerifySchema(initCtx); err != nil {
		return err
	}

	// 配置查询与订单读写共用一个 sql.DB，订单路由和补偿 Worker 随进程启动。
	// 不自动建表：必须先通过 config-center/cmd/migrate 执行 V12。
	rows, err := db.QueryContext(initCtx, `SELECT id, appid, game_id, env, game_order_id,
		amount, attach, game_notify_url, platform_order_no, paid_at, payment_status,
		notify_status, notify_attempts, last_notify_at, last_notify_error,
		notify_success_at, next_notify_at, created_at, updated_at
		FROM game_order LIMIT 0`)
	if err != nil {
		return fmt.Errorf("检查 game_order 表结构失败（需要 V12）: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("关闭 game_order 表结构检查结果失败: %w", err)
	}

	publicReader, err := service.NewCachedReader(repository, cfg.ConfigCache.Options())
	if err != nil {
		return err
	}
	defer publicReader.Close()
	orderReader, err := service.NewCachedOrderReader(repository, cfg.ConfigCache.Options())
	if err != nil {
		return err
	}
	defer orderReader.Close()
	idleConnTimeout, _ := time.ParseDuration(cfg.OrderNotify.IdleConnTimeout)
	notifier := notify.NewClientWithOptions(notify.Options{
		DisableKeepAlives:   cfg.OrderNotify.DisableKeepAlives,
		MaxIdleConns:        cfg.OrderNotify.MaxIdleConns,
		MaxIdleConnsPerHost: cfg.OrderNotify.MaxIdleConnsPerHost,
		MaxConnsPerHost:     cfg.OrderNotify.MaxConnsPerHost,
		IdleConnTimeout:     idleConnTimeout,
	})
	defer notifier.CloseIdleConnections()
	orders := &service.OrderService{
		ConfigReader:         orderReader,
		Orders:               store.NewOrderStore(db),
		PlatformSecretReader: orderReader,
		GameSecretReader:     orderReader,
		Notifier:             notifier,
		HostGate:             notify.NewHostGate(cfg.OrderNotify.HostConcurrency),
	}
	if err := orders.Validate(); err != nil {
		return err
	}

	idleInterval, _ := time.ParseDuration(cfg.OrderNotify.IdleInterval) // 已通过 settings.Load 校验
	workerCtx, stopWorker := context.WithCancel(context.Background())
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		orders.RunWorker(workerCtx, cfg.OrderNotify.Workers, idleInterval)
	}()
	defer stopWorker()

	requestTimeout, _ := time.ParseDuration(cfg.Server.RequestTimeout)
	routerOptions := api.RouterOptions{RequestTimeout: requestTimeout}
	health := bootstrap.NewHealthState()
	health.SetReady(true)
	server := &http.Server{
		Addr: cfg.Server.Address,
		Handler: logging.HTTPMetrics(cfg.Log, db, nil, health.Middleware(
			api.RouterWithOptions(service.NewConfigService(publicReader), db, routerOptions, orders),
		)),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	metricsServer, metricsErr := logging.StartPrivateMetrics(server)
	if metricsErr != nil {
		return metricsErr
	}
	if metricsServer != nil {
		defer metricsServer.Close()
	}
	errCh := make(chan error, 1)
	go func() {
		slog.Info("SDK Core 已启动", "address", cfg.Server.Address)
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
	stopWorker()
	slog.Info("SDK Core 正在关闭")

	shutdownCtx, done := context.WithTimeout(context.Background(), bootstrap.HTTPShutdownTimeout)
	defer done()
	shutdownErr := server.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		slog.Warn("HTTP 优雅关闭失败，正在关闭活动连接", "error", shutdownErr)
		shutdownErr = errors.Join(shutdownErr, server.Close())
	}

	var workerErr error
	select {
	case <-workerDone:
	case <-shutdownCtx.Done():
		workerErr = fmt.Errorf("发货工作线程关闭超时: %w", shutdownCtx.Err())
	}
	if err := errors.Join(listenErr, shutdownErr, workerErr); err != nil {
		return err
	}
	slog.Info("SDK Core 已停止")
	return nil
}
