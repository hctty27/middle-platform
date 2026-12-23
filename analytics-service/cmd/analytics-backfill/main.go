// analytics-backfill 将历史订单、旧 sdk_event_archive 与旧 sdk_chat_message 幂等回灌到 ClickHouse ops_analytics。
package main

import (
	"context"
	"database/sql"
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
	source := flag.String("source", "orders", "回溯数据源：orders | archive | chat")
	archiveStorage := flag.String("archive-storage", "clickhouse", "历史归档源类型（source=archive|chat 时生效）：mysql | clickhouse")
	archiveDSN := flag.String("archive-dsn", "", "历史归档源 DSN（clickhouse://... 或 mysql DSN；mysql 为空时复用 database.dsn）")
	fromRaw := flag.String("from", "", "起始时间（UTC，RFC3339 或 YYYY-MM-DD，可选）")
	toRaw := flag.String("to", "", "结束时间（UTC，不包含，可选）")
	batchSize := flag.Int("batch-size", 1000, "每批同步条数")
	flag.Parse()

	if *source != "orders" && *source != "archive" && *source != "chat" {
		fmt.Fprintf(os.Stderr, "不支持的回溯数据源: %q（支持 orders | archive | chat）\n", *source)
		os.Exit(1)
	}
	if (*source == "archive" || *source == "chat") && *archiveStorage != "mysql" && *archiveStorage != "clickhouse" {
		fmt.Fprintf(os.Stderr, "不支持的历史归档源类型: %q（支持 mysql | clickhouse）\n", *archiveStorage)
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
		fmt.Fprintln(os.Stderr, "连接 MySQL 失败")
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
		fmt.Fprintln(os.Stderr, "MySQL Ping 失败")
		os.Exit(1)
	}
	if err := chClient.Ping(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "ClickHouse Ping 失败")
		os.Exit(1)
	}
	if err := chClient.VerifySchema(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "Schema 校验失败: %v\n", err)
		os.Exit(1)
	}

	started := time.Now()
	if *source == "orders" {
		metaCache := meta.NewCache(db)
		if err := metaCache.Refresh(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "加载元数据缓存失败: %v\n", err)
			os.Exit(1)
		}
		syncer := ingest.NewOrderSyncer(db, chClient, metaCache, cfg.OrderSync)
		count, err := syncer.BackfillOrders(ctx, fromUTC, toUTC, *batchSize)
		if err != nil {
			fmt.Fprintf(os.Stderr, "历史订单回溯失败（已完成 %d 条）: %v\n", count, err)
			os.Exit(1)
		}
		fmt.Printf("回溯完成: source=orders rows=%d duration=%s\n", count, time.Since(started).Round(time.Millisecond))
		return
	}

	metaMap, err := ingest.LoadChannelMeta(ctx, db)
	if err != nil {
		fmt.Fprintf(os.Stderr, "加载渠道归属元数据失败: %v\n", err)
		os.Exit(1)
	}

	var srcMySQL *sql.DB
	var srcCH *ch.Client
	if *archiveStorage == "clickhouse" {
		if *archiveDSN == "" {
			fmt.Fprintln(os.Stderr, "archive-storage=clickhouse 时必须指定 -archive-dsn")
			os.Exit(1)
		}
		srcCH, err = ch.Open(*archiveDSN, 2, 1)
		if err != nil {
			fmt.Fprintln(os.Stderr, "初始化源 ClickHouse 失败（请检查 -archive-dsn）")
			os.Exit(1)
		}
		defer srcCH.Close()
		if err := srcCH.Ping(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "源 ClickHouse Ping 失败")
			os.Exit(1)
		}
	} else {
		if *archiveDSN == "" {
			srcMySQL = db
		} else {
			srcMySQL, err = bootstrap.OpenMySQL(bootstrap.MySQLConfig{
				DSN: *archiveDSN, MaxOpenConns: 4, MaxIdleConns: 2, ConnMaxLifetime: "10m",
			})
			if err != nil {
				fmt.Fprintln(os.Stderr, "初始化源 MySQL 失败（请检查 -archive-dsn）")
				os.Exit(1)
			}
			defer srcMySQL.Close()
			if err := srcMySQL.PingContext(ctx); err != nil {
				fmt.Fprintln(os.Stderr, "源 MySQL Ping 失败")
				os.Exit(1)
			}
		}
	}

	opts := ingest.ArchiveBackfillOptions{
		Storage:   *archiveStorage,
		FromUTC:   fromUTC,
		ToUTC:     toUTC,
		BatchSize: *batchSize,
	}
	if *source == "archive" {
		stats, err := ingest.BackfillArchive(ctx, metaMap, srcMySQL, srcCH, chClient, opts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "历史归档回溯失败（已扫描 %d）: %v\n", stats.Scanned, err)
			os.Exit(1)
		}
		fmt.Printf("回溯完成: source=archive storage=%s scanned=%d role=%d server_online=%d server_open=%d dedup_online=%d skipped=%d invalid=%d duration=%s\n",
			*archiveStorage, stats.Scanned, stats.RoleWritten, stats.ServerOnlineWritten, stats.ServerOpenWritten,
			stats.ServerOnlineDeduped, stats.Skipped, stats.Invalid, time.Since(started).Round(time.Millisecond))
		return
	}

	stats, err := ingest.BackfillChat(ctx, metaMap, srcMySQL, srcCH, chClient, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "历史聊天回溯失败（已扫描 %d）: %v\n", stats.Scanned, err)
		os.Exit(1)
	}
	fmt.Printf("回溯完成: source=chat storage=%s scanned=%d written=%d skipped=%d duration=%s\n",
		*archiveStorage, stats.Scanned, stats.Written, stats.Skipped, time.Since(started).Round(time.Millisecond))
}
