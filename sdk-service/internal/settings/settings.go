// Package settings 严格解析 SDK Service 配置。
package settings

import (
	"errors"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hitall.com/middle-platform/shared/bootstrap"
	"hitall.com/middle-platform/shared/logging"
)

// Database 定义 SDK Service 使用的 MySQL 连接池参数。
type Database struct {
	DSN             string `yaml:"dsn"`
	MaxOpenConns    int    `yaml:"maxOpenConns"`
	MaxIdleConns    int    `yaml:"maxIdleConns"`
	ConnMaxLifetime string `yaml:"-"`
}

// EventArchive 定义 SDK Service 的 NATS JetStream 事件归档配置。
type EventArchive struct {
	Enabled        bool   `yaml:"enabled"`
	URL            string `yaml:"url"`
	Stream         string `yaml:"stream"`
	Subject        string `yaml:"subject"`
	MaxAge         string `yaml:"maxAge"`
	MaxBytes       int64  `yaml:"maxBytes"`
	MaxMessages    int64  `yaml:"maxMessages"`
	Replicas       int    `yaml:"replicas"`
	ConnectTimeout string `yaml:"connectTimeout"`
	PublishTimeout string `yaml:"publishTimeout"`
}

var eventArchiveStreamPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}// Package settings 严格解析 SDK Service 配置。
package settings

import (
	"errors"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hitall.com/middle-platform/shared/bootstrap"
	"hitall.com/middle-platform/shared/logging"
)

// Database 定义 SDK Service 使用的 MySQL 连接池参数。
type Database struct {
	DSN             string `yaml:"dsn"`
	MaxOpenConns    int    `yaml:"maxOpenConns"`
	MaxIdleConns    int    `yaml:"maxIdleConns"`
	ConnMaxLifetime string `yaml:"-"`
}

)
var eventArchiveSubjectPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+([.][A-Za-z0-9_-]+)*// Package settings 严格解析 SDK Service 配置。
package settings

import (
	"errors"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hitall.com/middle-platform/shared/bootstrap"
	"hitall.com/middle-platform/shared/logging"
)

// Database 定义 SDK Service 使用的 MySQL 连接池参数。
type Database struct {
	DSN             string `yaml:"dsn"`
	MaxOpenConns    int    `yaml:"maxOpenConns"`
	MaxIdleConns    int    `yaml:"maxIdleConns"`
	ConnMaxLifetime string `yaml:"-"`
}

)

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
	EventArchive EventArchive `yaml:"eventArchive"`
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
	cfg.EventArchive = EventArchive{
		Stream: "SDK_EVENT_ARCHIVE", Subject: "sdk.event.archive",
		MaxAge: "168h", MaxBytes: 5 * 1024 * 1024 * 1024,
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
	if value, ok := os.LookupEnv("SDK_EVENT_ARCHIVE_ENABLED"); ok {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, errors.New("SDK_EVENT_ARCHIVE_ENABLED 配置不合法")
		}
		cfg.EventArchive.Enabled = parsed
	}
	if value, ok := os.LookupEnv("SDK_EVENT_ARCHIVE_URL"); ok {
		cfg.EventArchive.URL = value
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
	if err := validateEventArchive(cfg.EventArchive); err != nil {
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


// validateEventArchive rejects unbounded or unsafe JetStream archive settings.
func validateEventArchive(cfg EventArchive) error {
	if !eventArchiveStreamPattern.MatchString(cfg.Stream) ||
		!eventArchiveSubjectPattern.MatchString(cfg.Subject) {
		return errors.New("eventArchive stream 或 subject 配置不合法")
	}
	maxAge, err := time.ParseDuration(cfg.MaxAge)
	if err != nil || maxAge <= 0 || maxAge > 365*24*time.Hour {
		return errors.New("eventArchive.maxAge 必须在 0 到 365 天之间")
	}
	if cfg.MaxBytes < 1<<20 || cfg.MaxBytes > 1<<40 ||
		cfg.MaxMessages < 1 || cfg.MaxMessages > 1_000_000_000 {
		return errors.New("eventArchive 容量上限配置不合法")
	}
	if cfg.Replicas != 1 && cfg.Replicas != 3 && cfg.Replicas != 5 {
		return errors.New("eventArchive.replicas 只能是 1、3 或 5")
	}
	connectTimeout, err := time.ParseDuration(cfg.ConnectTimeout)
	if err != nil || connectTimeout <= 0 || connectTimeout > 30*time.Second {
		return errors.New("eventArchive.connectTimeout 必须在 0 到 30 秒之间")
	}
	publishTimeout, err := time.ParseDuration(cfg.PublishTimeout)
	if err != nil || publishTimeout <= 0 || publishTimeout > 5*time.Second {
		return errors.New("eventArchive.publishTimeout 必须在 0 到 5 秒之间")
	}
	if strings.TrimSpace(cfg.URL) == "" {
		if cfg.Enabled {
			return errors.New("启用事件归档时必须配置 eventArchive.url 或 SDK_EVENT_ARCHIVE_URL")
		}
		return nil
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "nats" && u.Scheme != "tls") ||
		u.Hostname() == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" ||
		strings.TrimSpace(cfg.URL) != cfg.URL {
		return errors.New("eventArchive.url 必须是合法的 nats:// 或 tls:// 地址")
	}
	return nil
}
