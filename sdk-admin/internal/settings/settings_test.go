package settings

import (
 "os"
 "path/filepath"
 "testing"
)
func TestAdminSettings(t *testing.T) {
 t.Setenv("SDK_ADMIN_ARCHIVE_STORAGE", "")
 t.Setenv("SDK_ADMIN_CLICKHOUSE_DSN", "")
 path := filepath.Join(t.TempDir(),"config.yaml")
 if err:=os.WriteFile(path,[]byte("database:\n  dsn: test-dsn\nadminAuth:\n  secret: 0123456789abcdef0123456789abcdef\n"),0600);err!=nil{t.Fatal(err)}
 cfg,err:=Load(path);if err!=nil{t.Fatal(err)}
 if cfg.Database.MaxOpenConns!=10 || cfg.Database.MaxIdleConns!=5 || cfg.Server.Address!=":8231" {t.Fatalf("unexpected defaults: %+v",cfg)}
 if cfg.Archive.Storage!="mysql" {t.Fatal("expected mysql archive default")}
 t.Setenv("SDK_ADMIN_ARCHIVE_STORAGE","other")
 if _,err:=Load(path);err==nil{t.Fatal("invalid archive storage accepted")}
 t.Setenv("SDK_ADMIN_ARCHIVE_STORAGE","clickhouse")
 if _,err:=Load(path);err==nil{t.Fatal("missing archive DSN accepted")}
 t.Setenv("SDK_ADMIN_CLICKHOUSE_DSN","clickhouse://localhost/test")
 cfg,err=Load(path);if err!=nil || cfg.Archive.Storage!="clickhouse" || cfg.Archive.ClickHouseDSN=="" {t.Fatalf("archive override: %v",err)}
 t.Setenv("SDK_ADMIN_ADDR","127.0.0.1:8231")
 cfg,err=Load(path);if err!=nil||cfg.Server.Address!="127.0.0.1:8231"{t.Fatalf("address override: %v",err)}
}
func TestAdminArchiveYAML(t *testing.T) {
 for _, key := range []string{"SDK_ADMIN_ARCHIVE_STORAGE", "SDK_ADMIN_CLICKHOUSE_DSN", "SDK_ADMIN_CHAT_SYNC_EPOCH", "SDK_ADMIN_ARCHIVE_BACKFILL_NOTICE"} {
  t.Setenv(key, "")
  if err := os.Unsetenv(key); err != nil { t.Fatal(err) }
 }
 path := filepath.Join(t.TempDir(), "config.yaml")
 const raw = `database:
  dsn: test-dsn
adminAuth:
  secret: 0123456789abcdef0123456789abcdef
archive:
  storage: clickhouse
  clickhouseDSN: clickhouse://localhost/ops_analytics
  chatSyncEpoch: 42
  backfillNotice: 历史回补中
`
 if err := os.WriteFile(path, []byte(raw), 0600); err != nil { t.Fatal(err) }
 cfg, err := Load(path)
 if err != nil || cfg.Archive.Storage != "clickhouse" || cfg.Archive.ClickHouseDSN != "clickhouse://localhost/ops_analytics" || cfg.Archive.ChatSyncEpoch != "42" || cfg.Archive.BackfillNotice != "历史回补中" { t.Fatalf("archive YAML: %v", err) }
 t.Setenv("SDK_ADMIN_CLICKHOUSE_DSN", "clickhouse://localhost/override")
 t.Setenv("SDK_ADMIN_CHAT_SYNC_EPOCH", "43")
 t.Setenv("SDK_ADMIN_ARCHIVE_BACKFILL_NOTICE", "")
 cfg, err = Load(path)
 if err != nil || cfg.Archive.ClickHouseDSN != "clickhouse://localhost/override" || cfg.Archive.ChatSyncEpoch != "43" || cfg.Archive.BackfillNotice != "" { t.Fatalf("archive override: %v", err) }
 t.Setenv("SDK_ADMIN_CHAT_SYNC_EPOCH", "-1")
 if _, err := Load(path); err == nil { t.Fatal("negative epoch accepted") }
 t.Setenv("SDK_ADMIN_ARCHIVE_STORAGE", "mysql")
 cfg, err = Load(path)
 if err != nil || cfg.Archive.Storage != "mysql" || cfg.Archive.ChatSyncEpoch != "" { t.Fatalf("mysql override: %v", err) }
}
func TestAdminSecretRequired(t *testing.T) {
 path := filepath.Join(t.TempDir(),"config.yaml")
 if err:=os.WriteFile(path,[]byte("database:\n  dsn: test-dsn\n"),0600);err!=nil{t.Fatal(err)}
 if _,err:=Load(path);err==nil {t.Fatal("admin secret must be required")}
}
