package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateConfig(t *testing.T) {
	base := Config{
		Server:      Server{Address: "127.0.0.1:8241"},
		Database:    Database{DSN: "readonly:pass@tcp(127.0.0.1:3306)/config_center", MaxOpenConns: 5, MaxIdleConns: 2},
		AnalyticsDB: Database{MaxOpenConns: 5, MaxIdleConns: 2, ConnMaxLifetime: "30m"},
		ClickHouse:  ClickHouse{DSN: "clickhouse://user:pass@127.0.0.1:19000/ops_analytics", MaxOpenConns: 10, MaxIdleConns: 4},
		NATS: NATS{
			Enabled: false, Stream: "SDK_OPS_ANALYTICS", DLQStream: "SDK_OPS_ANALYTICS_DLQ",
			SubjectPrefix: "sdk.ops.analytics", Durable: "analytics-ingest-v1",
			Replicas: 1, BatchSize: 500, FlushInterval: "1s", AckWait: "120s", MaxDeliver: 10, ConnectTimeout: "5s",
		},
		OrderSync: OrderSync{
			Enabled: true, Interval: "5s", BatchSize: 500, ReconcileInterval: "1h", ReconcileLookback: "24h",
		},
		Auth: Auth{Mode: "hmac", AdminSecret: "0123456789abcdef0123456789abcdef"},
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("valid config failed: %v", err)
	}

	// Enabled NATS without URL must fail
	n := base
	n.NATS.Enabled = true
	if err := n.Validate(); err == nil {
		t.Fatal("expected enabled NATS without URL to fail")
	}

	// Short HMAC secret must fail
	h := base
	h.Auth.AdminSecret = "short"
	if err := h.Validate(); err == nil {
		t.Fatal("expected short adminSecret to fail")
	}

	// Invalid analyticsDb pool must fail when DSN is set
	a := base
	a.AnalyticsDB = Database{DSN: "ops:pass@tcp(127.0.0.1:3306)/ops_analytics", MaxOpenConns: 2, MaxIdleConns: 5}
	if err := a.Validate(); err == nil {
		t.Fatal("expected invalid analyticsDb pool to fail")
	}
}

func TestEffectiveAnalyticsDBAndEnvOverride(t *testing.T) {
	base := Config{
		Database: Database{DSN: "ro:pass@tcp(127.0.0.1:3306)/config_center", MaxOpenConns: 5, MaxIdleConns: 2, ConnMaxLifetime: "30m"},
	}
	got, dedicated := base.EffectiveAnalyticsDB()
	if dedicated || got.DSN != base.Database.DSN {
		t.Fatalf("expected fallback to database.dsn, got dedicated=%v dsn=%q", dedicated, got.DSN)
	}

	withWS := base
	withWS.Workspace.DSN = "ws:pass@tcp(127.0.0.1:3306)/legacy_ws"
	got, dedicated = withWS.EffectiveAnalyticsDB()
	if !dedicated || got.DSN != withWS.Workspace.DSN || got.MaxOpenConns != 4 || got.MaxIdleConns != 1 {
		t.Fatalf("expected legacy workspace.dsn, got dedicated=%v %+v", dedicated, got)
	}

	withADB := withWS
	withADB.AnalyticsDB = Database{DSN: "ops:pass@tcp(127.0.0.1:3306)/ops_analytics", MaxOpenConns: 8, MaxIdleConns: 3, ConnMaxLifetime: "15m"}
	got, dedicated = withADB.EffectiveAnalyticsDB()
	if !dedicated || got.DSN != withADB.AnalyticsDB.DSN || got.MaxOpenConns != 8 || got.MaxIdleConns != 3 {
		t.Fatalf("expected analyticsDb.dsn precedence, got dedicated=%v %+v", dedicated, got)
	}

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	yamlBody := `
server:
  address: "127.0.0.1:8241"
database:
  dsn: "ro:pass@tcp(127.0.0.1:3306)/config_center"
  maxOpenConns: 5
  maxIdleConns: 2
clickhouse:
  dsn: "clickhouse://user:pass@127.0.0.1:19000/ops_analytics"
  maxOpenConns: 10
  maxIdleConns: 4
auth:
  mode: "hmac"
  adminSecret: "0123456789abcdef0123456789abcdef"
`
	if err := os.WriteFile(cfgPath, []byte(yamlBody), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANALYTICS_DB_DSN", "ops:pass@tcp(127.0.0.1:3306)/ops_analytics")
	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	got, dedicated = loaded.EffectiveAnalyticsDB()
	if !dedicated || got.DSN != "ops:pass@tcp(127.0.0.1:3306)/ops_analytics" {
		t.Fatalf("expected ANALYTICS_DB_DSN override, got dedicated=%v dsn=%q", dedicated, got.DSN)
	}

	legacyPath := filepath.Join(t.TempDir(), "legacy.yaml")
	legacyBody := yamlBody + `workspace:
  allowSharedHmac: true
  dsn: "ws:pass@tcp(127.0.0.1:3306)/legacy_ws"
ai:
  enabled: true
  baseUrl: "https://example.invalid"
  model: "legacy-model"
`
	if err := os.WriteFile(legacyPath, []byte(legacyBody), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(legacyPath); err != nil {
		t.Fatalf("legacy ai/workspace keys should be ignored, got error: %v", err)
	}
}

func TestValidateFeishuAppConfig(t *testing.T) {
	base := Config{
		Server:      Server{Address: "127.0.0.1:8241"},
		Database:    Database{DSN: "readonly:pass@tcp(127.0.0.1:3306)/config_center", MaxOpenConns: 5, MaxIdleConns: 2},
		AnalyticsDB: Database{MaxOpenConns: 5, MaxIdleConns: 2, ConnMaxLifetime: "30m"},
		ClickHouse:  ClickHouse{DSN: "clickhouse://user:pass@127.0.0.1:19000/ops_analytics", MaxOpenConns: 10, MaxIdleConns: 4},
		NATS: NATS{
			Enabled: false, Stream: "SDK_OPS_ANALYTICS", DLQStream: "SDK_OPS_ANALYTICS_DLQ",
			SubjectPrefix: "sdk.ops.analytics", Durable: "analytics-ingest-v1",
			Replicas: 1, BatchSize: 500, FlushInterval: "1s", AckWait: "120s", MaxDeliver: 10, ConnectTimeout: "5s",
		},
		OrderSync: OrderSync{
			Enabled: true, Interval: "5s", BatchSize: 500, ReconcileInterval: "1h", ReconcileLookback: "24h",
		},
		Auth: Auth{Mode: "hmac", AdminSecret: "0123456789abcdef0123456789abcdef"},
	}

	onlyID := base
	onlyID.Monitor.FeishuApp.AppID = "cli_dummy_123"
	if err := onlyID.Validate(); err == nil {
		t.Fatal("expected feishuApp with only appId to fail")
	}

	badBase := base
	badBase.Monitor.FeishuApp = FeishuApp{
		AppID:     "cli_dummy_123",
		AppSecret: "dummy_secret",
		BaseURL:   "https://evil.example.com",
	}
	if err := badBase.Validate(); err == nil {
		t.Fatal("expected invalid feishuApp baseUrl to fail")
	}

	good := base
	good.Monitor.FeishuApp = FeishuApp{
		AppID:     "cli_dummy_123",
		AppSecret: "dummy_secret",
		BaseURL:   "https://open.feishu.cn",
	}
	if err := good.Validate(); err != nil {
		t.Fatalf("expected valid feishuApp config to pass, got: %v", err)
	}

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	yamlBody := `
server:
  address: "127.0.0.1:8241"
database:
  dsn: "ro:pass@tcp(127.0.0.1:3306)/config_center"
  maxOpenConns: 5
  maxIdleConns: 2
clickhouse:
  dsn: "clickhouse://user:pass@127.0.0.1:19000/ops_analytics"
  maxOpenConns: 10
  maxIdleConns: 4
auth:
  mode: "hmac"
  adminSecret: "0123456789abcdef0123456789abcdef"
`
	if err := os.WriteFile(cfgPath, []byte(yamlBody), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANALYTICS_FEISHU_APP_ID", "cli_env_dummy")
	t.Setenv("ANALYTICS_FEISHU_APP_SECRET", "env_dummy_secret")
	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load with feishu env override failed: %v", err)
	}
	if loaded.Monitor.FeishuApp.AppID != "cli_env_dummy" || loaded.Monitor.FeishuApp.AppSecret != "env_dummy_secret" {
		t.Fatalf("unexpected feishuApp env override result: %+v", loaded.Monitor.FeishuApp)
	}
}