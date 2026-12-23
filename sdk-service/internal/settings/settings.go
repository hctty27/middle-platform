// Package settings 严格解析 SDK Service 配置。
package settings

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"hitall.com/middle-platform/shared/bootstrap"
	"hitall.com/middle-platform/shared/logging"
	"hitall.com/middle-platform/shared/opsanalytics"
)

// Database 定义 SDK Service 使用的 MySQL 连接池参数。
type Database struct {
	DSN             string `yaml:"dsn"`
	MaxOpenConns    int    `yaml:"maxOpenConns"`
	MaxIdleConns    int    `yaml:"maxIdleConns"`
	ConnMaxLifetime string `yaml:"-"`
}

// Analytics 定义运营分析与聊天事件的 NATS JetStream 发布配置。
type Analytics struct {
	Enabled        bool   `yaml:"enabled"`
	URL            string `yaml:"url"`
	Stream         string `yaml:"stream"`
	SubjectPrefix  string `yaml:"subjectPrefix"`
	MaxAge         string `yaml:"maxAge"`
	MaxBytes       int64  `yaml:"maxBytes"`
	MaxMessages    int64  `yaml:"maxMessages"`
	Replicas       int    `yaml:"replicas"`
	ConnectTimeout string `yaml:"connectTimeout"`
	PublishTimeout string `yaml:"publishTimeout"`
}

// Config 汇总服务监听、数据库、游戏超时、平台地址、事件归档及日志配置。
type Config struct {
	Server struct {
		Address        string `yaml:"address"`
		RequestTimeout string `yaml:"-"`
	} `yaml:"server"`
	Database    Database              `yaml:"database"`
	ConfigCache bootstrap.CacheConfig `yaml:"configCache"`
	Game        struct {
		Timeout string `yaml:"timeout"`
	} `yaml:"game"`
	Platform struct {
		EventReportURL      string `yaml:"eventReportURL"`
		SubscribeMessageURL string `yaml:"subscribeMessageURL"`
		UserCheckURL        string `yaml:"userCheckURL"`
		IsolateConnections bool   `yaml:"-"`
		MaxIdlePerHost     int    `yaml:"maxIdlePerHost"`
		EventMaxConns      int    `yaml:"eventMaxConns"`
	} `yaml:"platform"`
	// 仅用于兼容存量 YAML（KnownFields(true)），不再参与校验或启动依赖。
	DeprecatedEventArchive any `yaml:"eventArchive"`
	Analytics Analytics `yaml:"analytics"`
	Log logging.Config `yaml:"log"`
}

// Load 加载 YAML 配置并应用环境变量覆盖，同时校验必填项及连接池约束。
func Load(path string) (Config, error) {
	cfg := Config{}
	cfg.Server.Address = ":8221"
	cfg.Database = Database{MaxOpenConns: 10, MaxIdleConns: 5, ConnMaxLifetime: "30m"}
	cfg.Game.Timeout = "5s"
	cfg.ConfigCache = bootstrap.DefaultCacheConfig("5s")
	cfg.Server.RequestTimeout = "auto"
	cfg.Platform.IsolateConnections = true
	cfg.Platform.MaxIdlePerHost = 32
	cfg.Analytics = Analytics{
		Stream: opsanalytics.DefaultStream, SubjectPrefix: opsanalytics.DefaultSubjectPrefix,
		MaxAge: "0s", MaxBytes: 5 * 1024 * 1024 * 1024,
		MaxMessages: 10_000_000, Replicas: 1,
		ConnectTimeout: "2s", PublishTimeout: "500ms",
	}
	cfg.Log = logging.Default()
	if path == "" {
		path = "configs/config.yaml"
	}
	if err := bootstrap.ReadYAML(path, &cfg); err != nil {
		return Config{}, err
	}
	if value, ok := os.LookupEnv("SDK_SERVICE_DB_DSN"); ok {
		cfg.Database.DSN = value
	}
	if value, ok := os.LookupEnv("SDK_SERVICE_ADDR"); ok {
		cfg.Server.Address = value
	}
	if value, ok := os.LookupEnv("SDK_ANALYTICS_ENABLED"); ok {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, errors.New("SDK_ANALYTICS_ENABLED 配置不合法")
		}
		cfg.Analytics.Enabled = parsed
	}
	if value, ok := os.LookupEnv("SDK_ANALYTICS_URL"); ok {
		cfg.Analytics.URL = value
	}
	if err := cfg.Log.ApplyEnv(); err != nil {
		return Config{}, err
	}
	if strings.TrimSpace(cfg.Database.DSN) == "" {
		return Config{}, errors.New("必须配置 database.dsn")
	}
	if strings.TrimSpace(cfg.Server.Address) == "" {
		return Config{}, errors.New("server.address 不能为空")
	}
	// Keep the fixed idle pool consistent when maxOpenConns is tuned downward.
	cfg.Database.MaxIdleConns = min(cfg.Database.MaxIdleConns, cfg.Database.MaxOpenConns)
	if cfg.Database.MaxOpenConns < 1 || cfg.Database.MaxIdleConns < 0 ||
		cfg.Database.MaxIdleConns > cfg.Database.MaxOpenConns {
		return Config{}, errors.New("数据库连接池配置不合法")
	}
	if d, err := time.ParseDuration(cfg.Database.ConnMaxLifetime); err != nil || d <= 0 {
		return Config{}, errors.New("数据库连接生存时间不合法")
	}
	if err := validateAnalytics(cfg.Analytics); err != nil {
		return Config{}, err
	}
	if d, err := time.ParseDuration(cfg.Game.Timeout); err != nil || d <= 0 || d > 30*time.Second {
		return Config{}, errors.New("game.timeout 必须在 0 到 30 秒之间")
	}
	if cfg.Server.RequestTimeout == "auto" {
		gameTimeout, _ := time.ParseDuration(cfg.Game.Timeout)
		cfg.Server.RequestTimeout = (max(gameTimeout, 5*time.Second) + 3*time.Second).String()
	}
	if err := validatePerformance(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}


func validateAnalytics(cfg Analytics) error {
	if !opsanalytics.ValidStreamName(cfg.Stream) || !opsanalytics.ValidSubjectPrefix(cfg.SubjectPrefix) {
		return errors.New("analytics stream 或 subjectPrefix 配置不合法")
	}
	maxAge, err := time.ParseDuration(cfg.MaxAge)
	if err != nil || maxAge != 0 {
		return errors.New("analytics.maxAge 必须为 0s，避免未消费消息过期")
	}
	if cfg.MaxBytes < 1<<20 || cfg.MaxBytes > 1<<40 ||
		cfg.MaxMessages < 1 || cfg.MaxMessages > 1_000_000_000 {
		return errors.New("analytics 容量上限配置不合法")
	}
	if cfg.Replicas != 1 && cfg.Replicas != 3 && cfg.Replicas != 5 {
		return errors.New("analytics.replicas 只能是 1、3 或 5")
	}
	connectTimeout, err := time.ParseDuration(cfg.ConnectTimeout)
	if err != nil || connectTimeout <= 0 || connectTimeout > 30*time.Second {
		return errors.New("analytics.connectTimeout 必须在 0 到 30 秒之间")
	}
	publishTimeout, err := time.ParseDuration(cfg.PublishTimeout)
	if err != nil || publishTimeout <= 0 || publishTimeout > 5*time.Second {
		return errors.New("analytics.publishTimeout 必须在 0 到 5 秒之间")
	}
	if strings.TrimSpace(cfg.URL) == "" {
		if cfg.Enabled {
			return errors.New("启用运营分析时必须配置 analytics.url 或 SDK_ANALYTICS_URL")
		}
		return nil
	}
	return opsanalytics.ValidateNATSURL(cfg.URL)
}
