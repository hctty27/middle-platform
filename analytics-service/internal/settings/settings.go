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
	ReadOnlyDSN  string `yaml:"readOnlyDsn"`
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
	SSO         SSO    `yaml:"sso"`
}

// Workspace 定义钉选看板与 AI 对话历史可选的独立可写 MySQL 连接（留空复用 database.dsn）。
type Workspace struct {
	AllowSharedHMAC bool   `yaml:"allowSharedHmac"`
	DSN             string `yaml:"dsn"`
}

type AI struct {
	Enabled   bool   `yaml:"enabled"`
	BaseURL   string `yaml:"baseUrl"`
	APIKey    string `yaml:"apiKey"`
	Model     string `yaml:"model"`
	Timeout   string `yaml:"timeout"`
	MaxSteps  int    `yaml:"maxSteps"`
	MaxTokens int    `yaml:"maxTokens"`
}

type MCP struct {
	Enabled bool `yaml:"enabled"`
}

type Monitor struct {
	Enabled            bool   `yaml:"enabled"`
	TickInterval       string `yaml:"tickInterval"`
	EvalTimeout        string `yaml:"evalTimeout"`
	MaxRulesPerGame    int    `yaml:"maxRulesPerGame"`
	MinIntervalSeconds int    `yaml:"minIntervalSeconds"`
	DashboardURL       string `yaml:"dashboardUrl"`
}

type Config struct {
	Server      Server         `yaml:"server"`
	Database    Database       `yaml:"database"`
	AnalyticsDB Database       `yaml:"analyticsDb"`
	ClickHouse  ClickHouse     `yaml:"clickhouse"`
	NATS        NATS           `yaml:"nats"`
	OrderSync   OrderSync      `yaml:"orderSync"`
	Auth        Auth           `yaml:"auth"`
	Workspace   Workspace      `yaml:"workspace"`
	AI          AI             `yaml:"ai"`
	MCP         MCP            `yaml:"mcp"`
	Monitor     Monitor        `yaml:"monitor"`
	Log         logging.Config `yaml:"log"`
}

// EffectiveAnalyticsDB 返回 analytics_* 持久化表使用的 MySQL 配置与是否独立于 database.dsn。
// 优先级：analyticsDb.dsn > workspace.dsn（兼容旧配置） > database.dsn（回退）。
func (c Config) EffectiveAnalyticsDB() (Database, bool) {
	if strings.TrimSpace(c.AnalyticsDB.DSN) != "" {
		db := c.AnalyticsDB
		if db.MaxOpenConns <= 0 {
			db.MaxOpenConns = 5
		}
		if db.ConnMaxLifetime == "" {
			db.ConnMaxLifetime = c.Database.ConnMaxLifetime
		}
		return db, true
	}
	if strings.TrimSpace(c.Workspace.DSN) != "" {
		return Database{
			DSN:             c.Workspace.DSN,
			MaxOpenConns:    4,
			MaxIdleConns:    1,
			ConnMaxLifetime: c.Database.ConnMaxLifetime,
		}, true
	}
	return c.Database, false
}

func Load(path string) (Config, error) {
	cfg := Config{
		Server: Server{Address: "127.0.0.1:8241"},
		Database: Database{
			MaxOpenConns:    5,
			MaxIdleConns:    2,
			ConnMaxLifetime: "30m",
		},
		AnalyticsDB: Database{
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
		Auth: Auth{Mode: "hmac", SSO: defaultSSO()},
		AI: AI{
			Enabled:   false,
			Timeout:   "60s",
			MaxSteps:  6,
			MaxTokens: 4096,
		},
		MCP: MCP{
			Enabled: true,
		},
		Monitor: Monitor{
			Enabled:            true,
			TickInterval:       "30s",
			EvalTimeout:        "15s",
			MaxRulesPerGame:    50,
			MinIntervalSeconds: 60,
		},
		Log: logging.Default(),
	}
	if path == "" {
		path = "configs/config.yaml"
	}
	if err := bootstrap.ReadYAML(path, &cfg); err != nil {
		return Config{}, err
	}
	bootstrap.OverrideString("ANALYTICS_ADDR", &cfg.Server.Address)
	bootstrap.OverrideString("ANALYTICS_MYSQL_DSN", &cfg.Database.DSN)
	bootstrap.OverrideString("ANALYTICS_DB_DSN", &cfg.AnalyticsDB.DSN)
	bootstrap.OverrideString("ANALYTICS_WORKSPACE_MYSQL_DSN", &cfg.Workspace.DSN)
	bootstrap.OverrideString("ANALYTICS_CLICKHOUSE_DSN", &cfg.ClickHouse.DSN)
	bootstrap.OverrideString("ANALYTICS_CLICKHOUSE_RO_DSN", &cfg.ClickHouse.ReadOnlyDSN)
	bootstrap.OverrideString("ANALYTICS_AI_BASE_URL", &cfg.AI.BaseURL)
	bootstrap.OverrideString("ANALYTICS_AI_API_KEY", &cfg.AI.APIKey)
	bootstrap.OverrideString("ANALYTICS_AI_MODEL", &cfg.AI.Model)
	bootstrap.OverrideString("ANALYTICS_NATS_URL", &cfg.NATS.URL)
	bootstrap.OverrideString("ADMIN_AUTH_SECRET", &cfg.Auth.AdminSecret)
	bootstrap.OverrideString("ANALYTICS_AUTH_MODE", &cfg.Auth.Mode)
	if cfg.Auth.Mode == "sso" {
		if err := cfg.Auth.SSO.applyEnv(); err != nil {
			return Config{}, err
		}
	}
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
	if v, ok := os.LookupEnv("ANALYTICS_WORKSPACE_ALLOW_SHARED_HMAC"); ok {
		parsed, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, errors.New("ANALYTICS_WORKSPACE_ALLOW_SHARED_HMAC 配置不合法")
		}
		cfg.Workspace.AllowSharedHMAC = parsed
	}
	if v, ok := os.LookupEnv("ANALYTICS_AI_ENABLED"); ok {
		parsed, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, errors.New("ANALYTICS_AI_ENABLED 配置不合法")
		}
		cfg.AI.Enabled = parsed
	}
	if v, ok := os.LookupEnv("ANALYTICS_MCP_ENABLED"); ok {
		parsed, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, errors.New("ANALYTICS_MCP_ENABLED 配置不合法")
		}
		cfg.MCP.Enabled = parsed
	}
	if v, ok := os.LookupEnv("ANALYTICS_MONITOR_ENABLED"); ok {
		parsed, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, errors.New("ANALYTICS_MONITOR_ENABLED 配置不合法")
		}
		cfg.Monitor.Enabled = parsed
	}
	bootstrap.OverrideString("ANALYTICS_MONITOR_DASHBOARD_URL", &cfg.Monitor.DashboardURL)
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
	if strings.TrimSpace(c.AnalyticsDB.DSN) != "" {
		if c.AnalyticsDB.MaxOpenConns < 1 || c.AnalyticsDB.MaxIdleConns < 0 || c.AnalyticsDB.MaxIdleConns > c.AnalyticsDB.MaxOpenConns {
			return errors.New("analyticsDb 连接池配置不合法")
		}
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
	if err := validateAI(c.AI); err != nil {
		return err
	}
	if err := validateMonitor(c.Monitor); err != nil {
		return err
	}
	switch c.Auth.Mode {
	case "hmac":
		if len([]byte(c.Auth.AdminSecret)) < 32 {
			return errors.New("auth.mode=hmac 时 adminSecret / ADMIN_AUTH_SECRET 至少需要 32 字节")
		}
	case "sso":
		if strings.TrimSpace(c.AnalyticsDB.DSN) == "" {
			return errors.New("SSO 需要配置独立的 analyticsDb.dsn")
		}
		return c.Auth.SSO.validate()
	default:
		return fmt.Errorf("不支持的 auth.mode: %q（仅支持 hmac / sso）", c.Auth.Mode)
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

func validateAI(a AI) error {
	if !a.Enabled {
		if a.Timeout != "" {
			if d, err := time.ParseDuration(a.Timeout); err != nil || d <= 0 {
				return errors.New("ai.timeout 必须为正时长")
			}
		}
		return nil
	}
	if d, err := time.ParseDuration(a.Timeout); err != nil || d <= 0 {
		return errors.New("ai.timeout 必须为正时长")
	}
	if a.MaxSteps < 1 || a.MaxSteps > 20 {
		return errors.New("ai.maxSteps 必须在 1 到 20 之间")
	}
	if a.MaxTokens < 256 || a.MaxTokens > 32768 {
		return errors.New("ai.maxTokens 必须在 256 到 32768 之间")
	}
	if strings.TrimSpace(a.BaseURL) == "" || strings.TrimSpace(a.Model) == "" {
		return errors.New("启用 AI 时必须配置 ai.baseUrl 和 ai.model")
	}
	return nil
}

func validateMonitor(m Monitor) error {
	if !m.Enabled && m.TickInterval == "" && m.EvalTimeout == "" && m.MaxRulesPerGame == 0 && m.MinIntervalSeconds == 0 {
		return nil
	}
	for name, raw := range map[string]string{
		"tickInterval": m.TickInterval,
		"evalTimeout":  m.EvalTimeout,
	} {
		if d, err := time.ParseDuration(raw); err != nil || d <= 0 {
			return fmt.Errorf("monitor.%s 必须为正时长", name)
		}
	}
	if m.MaxRulesPerGame < 1 || m.MaxRulesPerGame > 500 {
		return errors.New("monitor.maxRulesPerGame 必须在 1 到 500 之间")
	}
	if m.MinIntervalSeconds < 30 || m.MinIntervalSeconds > 3600 {
		return errors.New("monitor.minIntervalSeconds 必须在 30 到 3600 之间")
	}
	return nil
}
