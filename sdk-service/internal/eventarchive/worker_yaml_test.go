package eventarchive

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerArchiveYAMLPrecedence(t *testing.T) {
	for _, key := range []string{"SDK_EVENT_WORKER_STORAGE", "SDK_EVENT_WORKER_CLICKHOUSE_DSN", "SDK_EVENT_WORKER_MANIFEST", "SDK_EVENT_WORKER_DSN", "SDK_EVENT_ARCHIVE_URL"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "worker.yaml")
	const config = `enabled: true
storage: clickhouse
clickhouseDSN: clickhouse://localhost:19000/sdk_analytics
cutoverSequence: 42
manifest: live.jsonl
databaseDSN: frozen
eventArchive:
  url: nats://localhost:4222
`
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadWorkerConfig(path)
	if err != nil || cfg.Storage != "clickhouse" || cfg.ClickHouseDSN != "clickhouse://localhost:19000/sdk_analytics" || cfg.CutoverSequence != 42 || cfg.Manifest != "live.jsonl" || cfg.DatabaseDSN != "frozen" {
		t.Fatalf("worker YAML: %v", err)
	}
	t.Setenv("SDK_EVENT_WORKER_CLICKHOUSE_DSN", "clickhouse://localhost/override")
	cfg, err = loadWorkerConfig(path)
	if err != nil || cfg.ClickHouseDSN != "clickhouse://localhost/override" {
		t.Fatalf("worker DSN override: %v", err)
	}
}
