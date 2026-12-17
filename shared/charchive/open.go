package charchive

import (
	"database/sql"
	"errors"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/ClickHouse/clickhouse-go/v2"
)

func OpenClickHouse(dsn string) (*sql.DB, error) {
	opts, err := clickhouse.ParseDSN(dsn)
	if err != nil || !strings.HasPrefix(dsn, "clickhouse://") || opts.Protocol != clickhouse.Native || len(opts.Addr) == 0 || opts.Addr[0] == "" || opts.Auth.Database == "" || opts.Debug || (opts.TLS != nil && opts.TLS.InsecureSkipVerify) {
		return nil, errors.New("ClickHouse 需要指定数据库的 Native DSN，禁止 debug 和跳过证书验证")
	}
	opts.DialTimeout = 5 * time.Second
	db := clickhouse.OpenDB(opts)
	db.SetMaxOpenConns(12)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(5 * time.Minute)
	return db, nil
}
