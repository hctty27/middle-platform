// Package settings 严格解析运营分析服务 YAML 配置并支持环境变量覆盖。
package settings

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"hitall.com/middle-platform/shared/bootstrap"
	"hitall.com/middle-platform/shared/logging"
	"hitall.com/middle-platform/shared/opsanalytics"
)

type Server struct {
	Address string `yaml:"address"`
}

type Database struct {
	DSN             string `yaml:"dsn"`
	MaxOpenConns    int    `yaml:"maxOpenConns"`
	MaxIdleConns    int    `yaml:"maxIdleConns"`
	ConnMaxLifetime string `yaml:"-"`
}

type ClickHouse struct {
	DSN          string `yaml:"dsn"`
	MaxOpenConns int    `yaml:"maxOpenConns"`
	MaxIdleConns int    `yaml:"maxIdleConns"`
}

type NATS struct {
	Enabled        bool   `yaml:"enabled"`
	URL            string `yaml:"url"`
	Stream         string `yaml:"stream"`
	DLQStream      string `yaml:"dlqStream"`
	SubjectPrefix  string `yaml:"subjectPrefix"`
	Durable        string `yaml:"durable"`
	Replicas       int    `yaml:"replicas"`
	BatchSize      int    `yaml:"batchSize"`
	FlushInterval  string `yaml:"flushInterval"`
	AckWait        string `yaml:"ackWait"`
	MaxDeliver     int    `yaml:"maxDeliver"`
	ConnectTimeout string `yaml:"connectTimeout"`
}

type OrderSync struct {
	Enabled           bool   `yaml:"enabled"`
	Interval          string `yaml:"interval"`
	BatchSize         int    `yaml:"batchSize"`
	ReconcileInterval string `yaml:"reconcileInterval"`
	ReconcileLookback string `yaml:"reconcileLookback"`
}

type Auth struct {
	Mode        string `yaml:"mode"`
	AdminSecret string `yaml:"adminSecret"`
}

type Config struct {
	Server     Server         `yaml:"server"`
	Database   Database       `yaml:"database"`
	ClickHouse ClickHouse     `yaml:"clickhouse"`
	NATS       NATS           `yaml:"nats"`
	OrderSync  OrderSync      `yaml:"orderSync"`
	Auth       Auth           `yaml:"auth"`
	Log        logging.Config `yaml:"log"`
}

func Load(path string) (Config, error) {
	cfg := Config{
		Server: Server{Address: "127.0.0.1:8241"},
		Database: Database{
			MaxOpenConns:    5,
			MaxIdleConns:    2,
			ConnMaxLifetime: "30m",
		},
		ClickHouse: ClickHouse{
			MaxOpenConns: 10,
			MaxIdleConns: 4,
		},
		NATS: NATS{
			Enabled:        false,
			Stream:         opsanalytics.DefaultStream,
			DLQStream:      opsanalytics.DefaultDLQStream,
			SubjectPrefix:  opsanalytics.DefaultSubjectPrefix,
			Durable:        "analytics-ingest-v1",
			Replicas:       1,
			BatchSize:      500,
			FlushInterval:  "1s",
			AckWait:        "120s",
			MaxDeliver:     10,
			ConnectTimeout: "5s",
		},
		OrderSync: OrderSync{
			Enabled:           true,
			Interval:          "5s",
			BatchSize:         500,
			ReconcileInterval: "1h",
			ReconcileLookback: "24h",
		},
		Auth: Auth{Mode: "hmac"},
		Log:  logging.Default(),
	}
	if path == "" {
		path = "configs/config.yaml"
	}
	if err := bootstrap.ReadYAML(path, &cfg); err != nil {
		return Config{}, err
	}
	bootstrap.OverrideString("ANALYTICS_ADDR", &cfg.Server.Address)
	bootstrap.OverrideString("ANALYTICS_MYSQL_DSN", &cfg.Database.DSN)
	bootstrap.OverrideString("ANALYTICS_CLICKHOUSE_DSN", &cfg.ClickHouse.DSN)
	bootstrap.OverrideString("ANALYTICS_NATS_URL", &cfg.NATS.URL)
	bootstrap.OverrideString("ADMIN_AUTH_SECRET", &cfg.Auth.AdminSecret)
	if v, ok := os.LookupEnv("ANALYTICS_NATS_ENABLED"); ok {
		parsed, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, errors.New("ANALYTICS_NATS_ENABLED 配置不合法")
		}
		cfg.NATS.Enabled = parsed
	}
	if v, ok := os.LookupEnv("ANALYTICS_ORDER_SYNC_ENABLED"); ok {
		parsed, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, errors.New("ANALYTICS_ORDER_SYNC_ENABLED 配置不合法")
		}
		cfg.OrderSync.Enabled = parsed
	}
	if err := cfg.Log.ApplyEnv(); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.Server.Address) == "" {
		return errors.New("server.address 不能为空")
	}
	if strings.TrimSpace(c.Database.DSN) == "" {
		return errors.New("必须配置 database.dsn 或 ANALYTICS_MYSQL_DSN")
	}
	if c.Database.MaxOpenConns < 1 || c.Database.MaxIdleConns < 0 || c.Database.MaxIdleConns > c.Database.MaxOpenConns {
		return errors.New("database 连接池配置不合法")
	}
	if strings.TrimSpace(c.ClickHouse.DSN) == "" {
		return errors.New("必须配置 clickhouse.dsn 或 ANALYTICS_CLICKHOUSE_DSN")
	}
	if c.ClickHouse.MaxOpenConns < 1 || c.ClickHouse.MaxIdleConns < 0 || c.ClickHouse.MaxIdleConns > c.ClickHouse.MaxOpenConns {
		return errors.New("clickhouse 连接池配置不合法")
	}
	if err := validateNATS(c.NATS); err != nil {
		return err
	}
	if err := validateOrderSync(c.OrderSync); err != nil {
		return err
	}
	switch c.Auth.Mode {
	case "hmac":
		if len([]byte(c.Auth.AdminSecret)) < 32 {
			return errors.New("auth.mode=hmac 时 adminSecret / ADMIN_AUTH_SECRET 至少需要 32 字节")
		}
	case "sso_jwt":
		// 预留阶段 5 接入公司 SSO
	default:
		return fmt.Errorf("不支持的 auth.mode: %q（仅支持 hmac / sso_jwt）", c.Auth.Mode)
	}
	return nil
}

func validateNATS(n NATS) error {
	if !opsanalytics.ValidStreamName(n.Stream) || !opsanalytics.ValidStreamName(n.DLQStream) || !opsanalytics.ValidStreamName(n.Durable) {
		return errors.New("nats stream/dlqStream/durable 名称不合法")
	}
	if !opsanalytics.ValidSubjectPrefix(n.SubjectPrefix) {
		return errors.New("nats.subjectPrefix 配置不合法")
	}
	if n.Replicas != 1 && n.Replicas != 3 && n.Replicas != 5 {
		return errors.New("nats.replicas 只能是 1、3 或 5")
	}
	if n.BatchSize < 1 || n.BatchSize > 5000 || n.MaxDeliver < 1 || n.MaxDeliver > 100 {
		return errors.New("nats batchSize/maxDeliver 配置不合法")
	}
	for name, raw := range map[string]string{
		"flushInterval":  n.FlushInterval,
		"ackWait":        n.AckWait,
		"connectTimeout": n.ConnectTimeout,
	} {
		if d, err := time.ParseDuration(raw); err != nil || d <= 0 {
			return fmt.Errorf("nats.%s 必须为正时长", name)
		}
	}
	if strings.TrimSpace(n.URL) == "" {
		if n.Enabled {
			return errors.New("启用 NATS 消费时必须配置 nats.url 或 ANALYTICS_NATS_URL")
		}
		return nil
	}
	return opsanalytics.ValidateNATSURL(n.URL)
}

func validateOrderSync(o OrderSync) error {
	if o.BatchSize < 1 || o.BatchSize > 10000 {
		return errors.New("orderSync.batchSize 必须在 1 到 10000 之间")
	}
	for name, raw := range map[string]string{
		"interval":          o.Interval,
		"reconcileInterval": o.ReconcileInterval,
		"reconcileLookback": o.ReconcileLookback,
	} {
		if d, err := time.ParseDuration(raw); err != nil || d <= 0 {
			return fmt.Errorf("orderSync.%s 必须为正时长", name)
		}
	}
	return nil
}
