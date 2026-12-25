// Package settings 严格解析 SDK Service 配置。
package settings

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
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

type WAL struct {
	Enabled bool `yaml:"enabled"`
	Directory string `yaml:"directory"`
	MaxBytes int64 `yaml:"maxBytes"`
	SegmentBytes int64 `yaml:"segmentBytes"`
	SyncInterval string `yaml:"syncInterval"`
	BatchSize int `yaml:"batchSize"`
}

type Publisher struct {
	Workers int `yaml:"workers"`
	RetryInitial string `yaml:"retryInitial"`
	RetryMax string `yaml:"retryMax"`
}

// Analytics 定义运营分析与聊天事件的 NATS JetStream 发布配置。
type Analytics struct {
	WAL WAL `yaml:"wal"`
	Publisher Publisher `yaml:"publisher"`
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
		WAL: WAL{MaxBytes: 5<<30, SegmentBytes: 64<<20, SyncInterval:"5ms", BatchSize:256},
		Publisher: Publisher{Workers:4, RetryInitial:"1s", RetryMax:"30s"},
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
	if err := resolveWALDirectory(&cfg.Analytics.WAL, os.Getenv("SDK_ANALYTICS_WAL_DIR"), os.Getenv("INSTANCE_ID")); err != nil {
		return Config{}, err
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
	if w := cfg.WAL; w.Enabled {
		interval, e := time.ParseDuration(w.SyncInterval)
		initial, e1 := time.ParseDuration(cfg.Publisher.RetryInitial)
		limit, e2 := time.ParseDuration(cfg.Publisher.RetryMax)
		if !cfg.Enabled || !filepath.IsAbs(w.Directory) || filepath.Dir(w.Directory) == w.Directory ||
			w.SegmentBytes < 1<<20 || w.SegmentBytes > 1<<30 || w.MaxBytes < 2*w.SegmentBytes || w.MaxBytes > 1<<40 ||
			w.BatchSize < 1 || w.BatchSize > 512 || e != nil || interval <= 0 || interval > 50*time.Millisecond {
			return errors.New("WAL 需要启用 analytics、独立绝对路径和合法容量及刷盘参数")
		}
		if cfg.Publisher.Workers < 1 || cfg.Publisher.Workers > 32 || e1 != nil || e2 != nil ||
			initial < 10*time.Millisecond || limit < initial || limit > 5*time.Minute {
			return errors.New("analytics.publisher 并发或重试参数不合法")
		}
	}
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

var walInstanceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

func resolveWALDirectory(w *WAL, override, instance string) error {
	if override != "" {
		w.Directory = override
	}
	if !w.Enabled {
		return nil
	}
	if w.Directory == "" {
		if !walInstanceName.MatchString(instance) {
			return errors.New("WAL 需要独立目录或有效的 INSTANCE_ID（字母、数字、下划线和短横线）")
		}
		w.Directory = filepath.Join("/data/middle-platform/data", instance, "wal")
	}
	if filepath.Clean(w.Directory) == string(filepath.Separator) {
		return errors.New("WAL 目录不能指向根目录")
	}
	return nil
}
