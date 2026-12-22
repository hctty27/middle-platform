// analytics-backfill 将历史 MySQL game_order 幂等回灌到 ClickHouse sdk_ops_analytics.dwd_game_order。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/ingest"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/settings"
	"hitall.com/middle-platform/shared/bootstrap"
)

func parseBound(raw string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		u := t.UTC()
		return &u, nil
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		u := t.UTC()
		return &u, nil
	}
	return nil, fmt.Errorf("无法解析时间 %q（支持 RFC3339 或 YYYY-MM-DD）", raw)
}

func main() {
	configPath := flag.String("config", "configs/config.yaml", "YAML 配置文件路径")
	source := flag.String("source", "orders", "回溯数据源：目前支持 orders")
	fromRaw := flag.String("from", "", "起始 created_at（UTC，RFC3339 或 YYYY-MM-DD，可选）")
	toRaw := flag.String("to", "", "结束 created_at（UTC，不包含，可选）")
	batchSize := flag.Int("batch-size", 1000, "每批同步订单数")
	flag.Parse()

	if *source != "orders" {
		fmt.Fprintf(os.Stderr, "不支持的回溯数据源: %q（当前支持 orders）\n", *source)
		os.Exit(1)
	}
	fromUTC, err := parseBound(*fromRaw)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	toUTC, err := parseBound(*toRaw)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	cfg, err := settings.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "加载配置失败: %v\n", err)
		os.Exit(1)
	}
	db, err := bootstrap.OpenMySQL(bootstrap.MySQLConfig{
		DSN:             cfg.Database.DSN,
		MaxOpenConns:    cfg.Database.MaxOpenConns,
		MaxIdleConns:    cfg.Database.MaxIdleConns,
		ConnMaxLifetime: cfg.Database.ConnMaxLifetime,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接 MySQL 失败: %v\n", err)
		os.Exit(1)
	}
	defer db.Close()

	chClient, err := ch.Open(cfg.ClickHouse.DSN, cfg.ClickHouse.MaxOpenConns, cfg.ClickHouse.MaxIdleConns)
	if err != nil {
		fmt.Fprintf(os.Stderr, "初始化 ClickHouse 失败: %v\n", err)
		os.Exit(1)
	}
	defer chClient.Close()

	ctx := context.Background()
	if err := db.PingContext(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "MySQL Ping 失败: %v\n", err)
		os.Exit(1)
	}
	if err := chClient.Ping(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "ClickHouse Ping 失败: %v\n", err)
		os.Exit(1)
	}
	if err := chClient.VerifySchema(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "Schema 校验失败: %v\n", err)
		os.Exit(1)
	}

	metaCache := meta.NewCache(db)
	if err := metaCache.Refresh(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "加载元数据缓存失败: %v\n", err)
		os.Exit(1)
	}

	started := time.Now()
	syncer := ingest.NewOrderSyncer(db, chClient, metaCache, cfg.OrderSync)
	count, err := syncer.BackfillOrders(ctx, fromUTC, toUTC, *batchSize)
	if err != nil {
		fmt.Fprintf(os.Stderr, "历史订单回溯失败（已完成 %d 条）: %v\n", count, err)
		os.Exit(1)
	}
	fmt.Printf("回溯完成: source=orders rows=%d duration=%s\n", count, time.Since(started).Round(time.Millisecond))
}
