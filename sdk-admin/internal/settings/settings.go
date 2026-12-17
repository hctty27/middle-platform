// Package settings 加载 SDK Admin 的单文件 YAML 配置。
package settings

import (
 "errors"
 "fmt"
 "strings"
 "strconv"

 "hitall.com/middle-platform/shared/bootstrap"
 "hitall.com/middle-platform/shared/logging"
)

type Config struct {
 Archive struct {
  Storage string `yaml:"storage"`
  ClickHouseDSN string `yaml:"clickhouseDSN"`
  ChatSyncEpoch string `yaml:"chatSyncEpoch"`
  BackfillNotice string `yaml:"backfillNotice"`
 } `yaml:"archive"`
 Log logging.Config `yaml:"log"`
 Server struct { Address string `yaml:"address"` } `yaml:"server"`
 Database struct {
  DSN string `yaml:"dsn"`
  MaxOpenConns int `yaml:"maxOpenConns"`
  MaxIdleConns int `yaml:"maxIdleConns"`
 } `yaml:"database"`
 AdminAuth struct { Secret string `yaml:"secret"` } `yaml:"adminAuth"`
}

func Load(path string) (Config,error) {
 cfg := Config{}
 cfg.Log = logging.Default()
 cfg.Log.AccessEnabled = false
 cfg.Server.Address = ":8231"
 cfg.Database.MaxOpenConns = 10
 cfg.Database.MaxIdleConns = 5
 if path == "" { path="configs/config.yaml" }
 if err := bootstrap.ReadYAML(path,&cfg); err != nil { return Config{},err }
 bootstrap.OverrideString("SDK_ADMIN_ARCHIVE_STORAGE", &cfg.Archive.Storage)
 if cfg.Archive.Storage=="" { cfg.Archive.Storage="mysql" }
 bootstrap.OverrideString("SDK_ADMIN_CLICKHOUSE_DSN", &cfg.Archive.ClickHouseDSN)
 switch cfg.Archive.Storage {
 case "mysql":
  cfg.Archive.ChatSyncEpoch = ""
  cfg.Archive.BackfillNotice = ""
 case "clickhouse":
  bootstrap.OverrideString("SDK_ADMIN_ARCHIVE_BACKFILL_NOTICE", &cfg.Archive.BackfillNotice)
  bootstrap.OverrideString("SDK_ADMIN_CHAT_SYNC_EPOCH", &cfg.Archive.ChatSyncEpoch)
  if cfg.Archive.ChatSyncEpoch!="" {
   if _,err:=strconv.ParseUint(cfg.Archive.ChatSyncEpoch,10,64);err!=nil || len(cfg.Archive.ChatSyncEpoch)>20 { return Config{},errors.New("archive.chatSyncEpoch 或 SDK_ADMIN_CHAT_SYNC_EPOCH 必须是无符号整数") }
  }
  if strings.TrimSpace(cfg.Archive.ClickHouseDSN)=="" { return Config{},errors.New("必须配置 archive.clickhouseDSN 或 SDK_ADMIN_CLICKHOUSE_DSN") }
 default:
  return Config{},errors.New("archive.storage 或 SDK_ADMIN_ARCHIVE_STORAGE 必须为 mysql 或 clickhouse")
 }
 bootstrap.OverrideString("SDK_ADMIN_ADDR", &cfg.Server.Address)
 bootstrap.OverrideString("SDK_ADMIN_DB_DSN", &cfg.Database.DSN)
 bootstrap.OverrideString("ADMIN_AUTH_SECRET", &cfg.AdminAuth.Secret)
 if err := cfg.Log.ApplyEnv(); err != nil { return Config{},err }
 if strings.TrimSpace(cfg.Database.DSN)=="" { return Config{},errors.New("必须配置 database.dsn 或 SDK_ADMIN_DB_DSN") }
 if strings.TrimSpace(cfg.Server.Address)=="" { return Config{},errors.New("必须配置 server.address") }
 if cfg.Database.MaxOpenConns<1 || cfg.Database.MaxIdleConns<0 || cfg.Database.MaxIdleConns>cfg.Database.MaxOpenConns {
  return Config{},errors.New("sdk-admin 数据库连接池配置不合法")
 }
 if len([]byte(cfg.AdminAuth.Secret))<32 { return Config{},fmt.Errorf("sdk-admin adminAuth.secret 至少需要 32 字节") }
 return cfg,nil
}
