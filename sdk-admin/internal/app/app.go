// Package app 负责 SDK Admin 服务的初始化和生命周期。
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

 "hitall.com/middle-platform/sdk-admin/internal/api"
 "hitall.com/middle-platform/sdk-admin/internal/settings"
 "hitall.com/middle-platform/shared/bootstrap"
 "hitall.com/middle-platform/shared/charchive"
 "hitall.com/middle-platform/shared/logging"
)

func Run(configPath string) error {
 cfg, err := settings.Load(configPath)
 if err != nil { return err }
 if err := logging.Init("sdk-admin", cfg.Log); err != nil { return fmt.Errorf("初始化日志失败: %w", err) }
 stopCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
 defer stop()
 db, err := bootstrap.OpenMySQL(bootstrap.MySQLConfig{
  DSN: cfg.Database.DSN, MaxOpenConns: cfg.Database.MaxOpenConns,
  MaxIdleConns: cfg.Database.MaxIdleConns, ConnMaxLifetime: "30m",
 })
 if err != nil { return err }
 defer db.Close()
 initCtx, cancel := context.WithTimeout(stopCtx, 10*time.Second)
 defer cancel()
 if err := db.PingContext(initCtx); err != nil { return fmt.Errorf("连接配置中心数据库失败: %w", err) }
 var archive *sql.DB
 if cfg.Archive.Storage == "clickhouse" {
  archive, err = charchive.OpenClickHouse(cfg.Archive.ClickHouseDSN)
  if err != nil { return errors.New("初始化 ClickHouse 连接失败，请检查 SDK_ADMIN_CLICKHOUSE_DSN") }
  defer archive.Close()
  if err := archive.PingContext(initCtx); err != nil { return errors.New("连接 ClickHouse 失败，请检查地址、凭据及数据库权限") }
 }
 health := bootstrap.NewHealthState()
 health.SetReady(true)
 server := &http.Server{
  Addr: cfg.Server.Address,
  Handler: logging.HTTPMetrics(cfg.Log, db, nil, health.Middleware(api.RouterWithArchive(db, cfg.AdminAuth.Secret, archive, cfg.Archive.ChatSyncEpoch, cfg.Archive.BackfillNotice))),
  ReadHeaderTimeout: 5*time.Second, ReadTimeout: 10*time.Second,
  WriteTimeout: 15*time.Second, IdleTimeout: 60*time.Second,
 }
 metricsServer, metricsErr := logging.StartPrivateMetrics(server)
 if metricsErr != nil {
  return metricsErr
 }
 if metricsServer != nil {
  defer metricsServer.Close()
 }
 dashboard, dashboardErr := api.StartDashboard()
 if dashboardErr != nil { return dashboardErr }
 if dashboard != nil { defer dashboard.Close() }
 errCh := make(chan error, 1)
 go func() {
  slog.Info("SDK Admin 已启动", "address", cfg.Server.Address)
  errCh <- server.ListenAndServe()
 }()
 var listenErr error
 select {
 case <-stopCtx.Done():
 case err := <-errCh:
  if !errors.Is(err,http.ErrServerClosed) { listenErr = err }
 }
 health.SetReady(false)
 stop()
 slog.Info("SDK Admin 正在关闭")
 shutdownCtx, done := context.WithTimeout(context.Background(), bootstrap.HTTPShutdownTimeout)
 defer done()
 shutdownErr := server.Shutdown(shutdownCtx)
 if shutdownErr != nil {
  slog.Warn("HTTP 优雅关闭失败，正在关闭活动连接", "error", shutdownErr)
  shutdownErr = errors.Join(shutdownErr, server.Close())
 }
 if err := errors.Join(listenErr, shutdownErr); err != nil { return err }
 slog.Info("SDK Admin 已停止")
 return nil
}
