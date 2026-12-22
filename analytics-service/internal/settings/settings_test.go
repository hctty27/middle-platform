package settings

import "testing"

func TestValidateConfig(t *testing.T) {
	base := Config{
		Server:     Server{Address: "127.0.0.1:8241"},
		Database:   Database{DSN: "readonly:pass@tcp(127.0.0.1:3306)/config_center", MaxOpenConns: 5, MaxIdleConns: 2},
		ClickHouse: ClickHouse{DSN: "clickhouse://user:pass@127.0.0.1:19000/sdk_ops_analytics", MaxOpenConns: 10, MaxIdleConns: 4},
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
}
