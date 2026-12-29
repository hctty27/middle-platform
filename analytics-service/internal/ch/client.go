// Package ch 负责运营分析 ClickHouse Native 连接、Schema 检查、消息解析与批量写入。
package ch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

var ShanghaiLoc = mustLoadShanghai()

func mustLoadShanghai() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}

// RequiredTables 列出 ops_analytics 必须存在的 9 张核心表。
var RequiredTables = []string{
	"dwd_role_event",
	"dwd_server_online",
	"dwd_server_open",
	"dwd_game_order",
	"dwd_chat_message",
	"dim_user_first_seen",
	"dim_user_first_pay",
	"dim_role_profile",
	"dwd_user_daily_activity",
}

// Client 封装 Native ClickHouse 连接与数据库名。
type Client struct {
	conn     driver.Conn
	database string
}

// Open 建立经严格校验的 ClickHouse Native 连接。
func Open(dsn string, maxOpen, maxIdle int) (*Client, error) {
	return open(dsn, maxOpen, maxIdle, false)
}

func OpenReadOnly(dsn string, maxOpen, maxIdle int) (*Client, error) {
	return open(dsn, maxOpen, maxIdle, true)
}

func open(dsn string, maxOpen, maxIdle int, readOnly bool) (*Client, error) {
	opts, err := clickhouse.ParseDSN(dsn)
	if err != nil || !strings.HasPrefix(dsn, "clickhouse://") ||
		opts.Protocol != clickhouse.Native || len(opts.Addr) == 0 || opts.Addr[0] == "" ||
		opts.Auth.Database == "" || opts.Debug || (opts.TLS != nil && opts.TLS.InsecureSkipVerify) {
		return nil, errors.New("ClickHouse 需要指定数据库的 Native DSN，禁止 debug 和跳过证书验证")
	}
	opts.DialTimeout = 5 * time.Second
	opts.MaxOpenConns = maxOpen
	opts.MaxIdleConns = maxIdle
	opts.ConnMaxLifetime = 10 * time.Minute
	opts.Compression = &clickhouse.Compression{Method: clickhouse.CompressionLZ4}
	// readonly=1 的查询账户只能使用服务端配置的资源限制。
	opts.Settings = nil
	if !readOnly {
		opts.Settings = clickhouse.Settings{"max_execution_time": 60}
	}
	conn, err := clickhouse.Open(opts)
	if err != nil {
		return nil, errors.New("初始化 ClickHouse 客户端失败")
	}
	return &Client{conn: conn, database: opts.Auth.Database}, nil
}

// Conn 返回底层 Native 连接（供高级查询或测试复用）。
func (c *Client) Conn() driver.Conn { return c.conn }

// Database 返回目标数据库名。
func (c *Client) Database() string { return c.database }

// Ping 检查连通性。
func (c *Client) Ping(ctx context.Context) error { return c.conn.Ping(ctx) }

// Close 关闭连接池。
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// VerifySchema 检查 9 张核心表是否均已创建（不自动建表）。
func (c *Client) VerifySchema(ctx context.Context) error {
	rows, err := c.conn.Query(ctx,
		"SELECT name, sorting_key FROM system.tables WHERE database = ?", c.database)
	if err != nil {
		return fmt.Errorf("检查 ClickHouse 表结构失败: %w", err)
	}
	defer rows.Close()
	existing := make(map[string]bool, len(RequiredTables))
	for rows.Next() {
		var name, key string
		if err := rows.Scan(&name, &key); err != nil {
			return err
		}
		if !validServerKey(name, key) {
			return fmt.Errorf("ClickHouse %s.%s 排序键缺少完整区服身份，请先执行 db/clickhouse/migrations/ 对应迁移脚本", c.database, name)
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var missing []string
	for _, tbl := range RequiredTables {
		if !existing[tbl] {
			missing = append(missing, tbl)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("ClickHouse 库 %s 缺少表: %s（请先执行 db/clickhouse/ops_analytics_standalone.sql）",
			c.database, strings.Join(missing, ", "))
	}
	return nil
}

func validServerKey(table, key string) bool {
	want := "game_id,env,region_id,server_group_id,server_id"
	switch table {
	case "dwd_server_online":
		want += ",stat_time_5m"
	case "dwd_server_open":
	default:
		return true
	}
	return strings.NewReplacer(" ", "", "`", "").Replace(key) == want
}
