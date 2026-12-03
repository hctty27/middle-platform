package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	_ "github.com/go-sql-driver/mysql"
	"hitall.com/middle-platform/sdk-core/internal/model"
)

// TestLookupMySQL 使用真实 MySQL 验证单次 JOIN 的环境关联、状态过滤与大区 JSON。
func TestLookupMySQL(t *testing.T) {
	dsn := os.Getenv("TEST_SDK_CORE_DB_DSN")
	if dsn == "" {
		t.Skip("set TEST_SDK_CORE_DB_DSN to run MySQL integration test")
	}

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx := context.Background()
	if err := db.PingContext(ctx); err != nil {
		t.Fatal(err)
	}

	schema := []string{
		"DROP TABLE IF EXISTS sdk_node_config",
		"DROP TABLE IF EXISTS sdk_channel_app",
		"DROP TABLE IF EXISTS config_node",
		`CREATE TABLE config_node (
            id BIGINT PRIMARY KEY,
            node_type VARCHAR(32) NOT NULL,
            code VARCHAR(128) NOT NULL,
            status TINYINT NOT NULL,
            config JSON NOT NULL,
            game_id BIGINT NULL,
            region_id BIGINT NULL,
            env_type VARCHAR(16) NULL
        ) ENGINE=InnoDB`,
		`CREATE TABLE sdk_node_config (node_id BIGINT PRIMARY KEY,config JSON NOT NULL) ENGINE=InnoDB`,
		`CREATE TABLE sdk_channel_app (
            id BIGINT PRIMARY KEY,
            game_id BIGINT NOT NULL,
            code VARCHAR(128) NOT NULL UNIQUE,
            name VARCHAR(128) NOT NULL,
            status TINYINT NOT NULL,
            config JSON NOT NULL,
            prod_server_group_id BIGINT NULL,
            test_server_group_id BIGINT NULL
        ) ENGINE=InnoDB`,
		`INSERT INTO config_node (id,node_type,code,status,config,game_id,region_id,env_type) VALUES
            (1,'game','game1001',1,'{"gameKey":"main","login":{"sdk":{"enabled":true}}}',NULL,NULL,NULL),
            (2,'region','region-prod',1,'{"regionKey":"prod","login":{"url":"https://prod.example.com"}}',1,NULL,'prod'),
            (3,'region','region-test',1,'{"regionKey":"test"}',1,NULL,'test'),
            (5,'server_group','group-prod',1,'{"groupKey":"p"}',1,2,NULL),
            (6,'server_group','group-test',1,'{"groupKey":"t"}',1,3,NULL),
            (8,'region','region-extra-test',1,'{"regionKey":"extra-test"}',1,NULL,'test'),
            (9,'server_group','group-extra-test',1,'{"groupKey":"tr"}',1,8,NULL)`,
		`INSERT INTO sdk_node_config(node_id,config) VALUES (1,'{"gameKey":"main"}')`,
		`INSERT INTO sdk_channel_app
            (id,game_id,code,name,status,config,prod_server_group_id,test_server_group_id)
          VALUES (10,1,'app1001','Demo',1,'{"tsKey":"abc"}',5,6),
                 (11,1,'app-extra-test','Demo Extra Test',1,'{"tsKey":"abc"}',NULL,9)`,
	}
	for _, query := range schema {
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatalf("schema setup: %v; SQL: %s", err, query)
		}
	}
	t.Cleanup(func() {
		db.ExecContext(context.Background(), "DROP TABLE IF EXISTS sdk_node_config")
		db.ExecContext(context.Background(), "DROP TABLE IF EXISTS sdk_channel_app")
		db.ExecContext(context.Background(), "DROP TABLE IF EXISTS config_node")
	})

	store := NewStore(db)
	if err := store.VerifySchema(ctx); err != nil {
		t.Fatal(err)
	}
	const demoSecret = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	_, err = db.ExecContext(ctx, "UPDATE sdk_node_config SET config=JSON_SET(config,'$.gameSecret',?) WHERE node_id=1", demoSecret)
	if err != nil {
		t.Fatal(err)
	}
	rawGame, err := store.LookupGameConfig(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	var gameWithSecret map[string]any
	if err = json.Unmarshal(rawGame, &gameWithSecret); err != nil || gameWithSecret["gameSecret"] != demoSecret {
		t.Fatalf("game secret lookup: %v", err)
	}
	if _, err = store.LookupGameConfig(ctx, 999999); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("unexpected missing game: %v", err)
	}

	for _, tc := range []struct{ env, regionCode, groupCode, regionKey string }{
		{"prod", "region-prod", "group-prod", "prod"},
		{"test", "region-test", "group-test", "test"},
	} {
		t.Run(tc.env, func(t *testing.T) {
			app, group, err := store.Lookup(ctx, "app1001", tc.env)
			if err != nil {
				t.Fatal(err)
			}
			if app.ID != 10 || app.Code != "app1001" || app.GameCode != "game1001" ||
				string(app.Config) == "" || group.RegionCode != tc.regionCode ||
				group.ServerGroupCode != tc.groupCode {
				t.Fatalf("unexpected app or group: %+v %+v", app, group)
			}
			if !jsonHasRegionKey(group.RegionConfig, tc.regionKey) {
				t.Fatalf("region config mismatch: %s", group.RegionConfig)
			}
			var gameConfig map[string]any
			if err := json.Unmarshal(app.GameConfig, &gameConfig); err != nil {
				t.Fatal(err)
			}
			if gameConfig["gameKey"] != "main" {
				t.Fatalf("unexpected game JSON: %s", app.GameConfig)
			}
			if len(group.Config) == 0 {
				t.Fatal("missing server group JSON")
			}
			publicConfig, err := store.LookupPublicConfig(ctx, "app1001", tc.env)
			if err != nil {
				t.Fatal(err)
			}
			if publicConfig.SnKey != "app1001" || publicConfig.ZoneKey != tc.groupCode ||
				publicConfig.TsKey == nil || *publicConfig.TsKey != "abc" {
				t.Fatalf("unexpected public SDK config: %+v", publicConfig)
			}
		})
	}

	// 测试专属渠道不应回退到正式环境；review 只在 SDK 入口归一化。
	app, group, err := store.Lookup(ctx, "app-extra-test", "test")
	if err != nil || app.ID != 11 || group.RegionCode != "region-extra-test" || group.ServerGroupCode != "group-extra-test" {
		t.Fatalf("test-only route: %+v %+v %v", app, group, err)
	}
	if _, _, err := store.Lookup(ctx, "app-extra-test", "prod"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("production must not fall back to test: %v", err)
	}

	// 未配置的 tsKey 省略，空字符串保留，错误类型拒绝返回。
	for _, tc := range []struct {
		raw      string
		expected *string
		invalid  bool
	}{
		{`{}`, nil, false},
		{`{"tsKey":null}`, nil, false},
		{`{"tsKey":""}`, stringPointer(""), false},
		{`{"tsKey":123}`, nil, true},
		{`{"tsKey":{"secret":"x"}}`, nil, true},
	} {
		if _, err := db.ExecContext(ctx, "UPDATE sdk_channel_app SET config=? WHERE id=10", tc.raw); err != nil {
			t.Fatal(err)
		}
		got, err := store.LookupPublicConfig(ctx, "app1001", "prod")
		if tc.invalid {
			if !errors.Is(err, model.ErrInvalidConfig) {
				t.Fatalf("config=%s: got %v", tc.raw, err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got.TsKey, tc.expected) {
			t.Fatalf("config=%s: tsKey=%v, want=%v, err=%v", tc.raw, got.TsKey, tc.expected, err)
		}
		if string(got.Features) != "{}" {
			t.Fatalf("config=%s: absent features should default to {}, got %s", tc.raw, got.Features)
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE sdk_channel_app SET config='{"tsKey":"abc"}' WHERE id=10`); err != nil {
		t.Fatal(err)
	}

	// 迁移前的旧版平铺 features 在过渡期对两个环境保持相同结果。
	legacyConfig := `{"tsKey":"abc","features":{"checkText":1,"ratio":1.5,"mode":"strict","enabled":true,"nested":{"flag":false,"empty":null},"languages":["zh-CN",2,true]}}`
	if _, err := db.ExecContext(ctx, "UPDATE sdk_channel_app SET config=? WHERE id=10", legacyConfig); err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"test", "prod"} {
		publicConfig, err := store.LookupPublicConfig(ctx, "app1001", env)
		if err != nil {
			t.Fatal(err)
		}
		var featureValues map[string]any
		if err := json.Unmarshal(publicConfig.Features, &featureValues); err != nil {
			t.Fatal(err)
		}
		if featureValues["checkText"] != float64(1) || featureValues["ratio"] != 1.5 ||
			featureValues["mode"] != "strict" || featureValues["enabled"] != true {
			t.Fatalf("%s legacy features scalar values changed: %s", env, publicConfig.Features)
		}
		nested, ok := featureValues["nested"].(map[string]any)
		if !ok || nested["flag"] != false || nested["empty"] != nil {
			t.Fatalf("%s legacy features nested object changed: %s", env, publicConfig.Features)
		}
		languages, ok := featureValues["languages"].([]any)
		if !ok || len(languages) != 3 || languages[0] != "zh-CN" || languages[1] != float64(2) || languages[2] != true {
			t.Fatalf("%s legacy features array changed: %s", env, publicConfig.Features)
		}
	}

	// 执行 V0031 的数据转换后，旧配置会分别复制到两个环境。
	if _, err := db.ExecContext(ctx, `
		UPDATE sdk_channel_app
		SET config=JSON_SET(
			config,
			'$.features',
			JSON_OBJECT(
				'test', JSON_EXTRACT(config, '$.features'),
				'prod', JSON_EXTRACT(config, '$.features')
			)
		)
		WHERE id=10
		  AND JSON_TYPE(JSON_EXTRACT(config, '$.features'))='OBJECT'
		  AND NOT (
			JSON_TYPE(JSON_EXTRACT(config, '$.features.test'))='OBJECT'
			AND JSON_TYPE(JSON_EXTRACT(config, '$.features.prod'))='OBJECT'
		  )`); err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"test", "prod"} {
		publicConfig, err := store.LookupPublicConfig(ctx, "app1001", env)
		if err != nil {
			t.Fatal(err)
		}
		var featureValues map[string]any
		if err := json.Unmarshal(publicConfig.Features, &featureValues); err != nil ||
			featureValues["checkText"] != float64(1) {
			t.Fatalf("%s migrated features were not copied: %s err=%v", env, publicConfig.Features, err)
		}
	}

	// 新格式按请求环境返回独立对象，不泄漏另一环境的配置。
	environmentConfig := `{"tsKey":"abc","features":{"test":{"checkText":1,"ratio":1.5,"mode":"test","enabled":true,"nested":{"flag":false,"empty":null},"languages":["zh-CN",2,true]},"prod":{"checkText":0,"ratio":2.5,"mode":"prod","enabled":false,"nested":{"flag":true},"languages":["en-US"]}}}`
	if _, err := db.ExecContext(ctx, "UPDATE sdk_channel_app SET config=? WHERE id=10", environmentConfig); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		env, mode string
		checkText float64
		enabled   bool
	}{
		{"test", "test", 1, true},
		{"prod", "prod", 0, false},
	} {
		t.Run("features_"+tc.env, func(t *testing.T) {
			publicConfig, err := store.LookupPublicConfig(ctx, "app1001", tc.env)
			if err != nil {
				t.Fatal(err)
			}
			var featureValues map[string]any
			if err := json.Unmarshal(publicConfig.Features, &featureValues); err != nil {
				t.Fatal(err)
			}
			if featureValues["checkText"] != tc.checkText || featureValues["mode"] != tc.mode ||
				featureValues["enabled"] != tc.enabled {
				t.Fatalf("%s features mismatch: %s", tc.env, publicConfig.Features)
			}
			if _, leaked := featureValues["prod"]; leaked {
				t.Fatalf("%s response leaked environment wrapper: %s", tc.env, publicConfig.Features)
			}
		})
	}

	for _, invalid := range []string{
		`{"tsKey":"abc","features":null}`,
		`{"tsKey":"abc","features":[]}`,
		`{"tsKey":"abc","features":"invalid"}`,
		`{"tsKey":"abc","features":1}`,
	} {
		if _, err := db.ExecContext(ctx, "UPDATE sdk_channel_app SET config=? WHERE id=10", invalid); err != nil {
			t.Fatal(err)
		}
		if _, err := store.LookupPublicConfig(ctx, "app1001", "prod"); !errors.Is(err, model.ErrInvalidConfig) {
			t.Fatalf("invalid features root %s: %v", invalid, err)
		}
	}
	oversized := `{"features":{"test":{"payload":"` + strings.Repeat("x", model.MaxFeaturesBytes) + `"},"prod":{}}}`
	if _, err := db.ExecContext(ctx, "UPDATE sdk_channel_app SET config=? WHERE id=10", oversized); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LookupPublicConfig(ctx, "app1001", "prod"); !errors.Is(err, model.ErrInvalidConfig) {
		t.Fatalf("oversized features should be rejected, got %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sdk_channel_app SET config='{"tsKey":"abc"}' WHERE id=10`); err != nil {
		t.Fatal(err)
	}

	// 未绑定、区服组禁用、大区禁用、游戏禁用、渠道禁用均不可返回配置。
	assertLookupNotFound(t, store, "review")
	assertPublicConfigNotFound(t, store, "review")
	if _, err := db.ExecContext(ctx, "UPDATE config_node SET status=0 WHERE id=5"); err != nil {
		t.Fatal(err)
	}
	assertLookupNotFound(t, store, "prod")
	assertPublicConfigNotFound(t, store, "prod")
	if _, err := db.ExecContext(ctx, "UPDATE config_node SET status=0 WHERE id=3"); err != nil {
		t.Fatal(err)
	}
	assertLookupNotFound(t, store, "test")
	assertPublicConfigNotFound(t, store, "test")
	if _, err := db.ExecContext(ctx, "UPDATE config_node SET status=0 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	assertLookupNotFound(t, store, "prod")
	assertPublicConfigNotFound(t, store, "prod")
	// 支付密钥位于渠道包顶层，独立于大区绑定和当前启用状态。
	_, err = db.ExecContext(ctx,
		`UPDATE sdk_channel_app SET config='{"tsKey":"abc","appSecret":"integration-secret"}' WHERE id=10`)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := store.LookupPlatformSecret(ctx, "app1001")
	if err != nil || secret != "integration-secret" {
		t.Fatalf("load app secret: got %q err %v", secret, err)
	}
	if _, err = store.LookupPlatformSecret(ctx, "missing-app"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("missing app: %v", err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE sdk_channel_app SET status=0 WHERE id=10"); err != nil {
		t.Fatal(err)
	}
	secret, err = store.LookupPlatformSecret(ctx, "app1001")
	if err != nil || secret != "integration-secret" {
		t.Fatalf("inactive app historical callback: got %q err %v", secret, err)
	}
	if _, err = db.ExecContext(ctx,
		`UPDATE sdk_channel_app SET config='{"tsKey":"abc"}' WHERE id=10`); err != nil {
		t.Fatal(err)
	}
	if _, err = store.LookupPlatformSecret(ctx, "app1001"); !errors.Is(err, model.ErrInvalidConfig) {
		t.Fatalf("missing appSecret: %v", err)
	}
	assertLookupNotFound(t, store, "prod")
	assertPublicConfigNotFound(t, store, "prod")
}

func assertLookupNotFound(t *testing.T, store *Store, env string) {
	t.Helper()
	_, group, err := store.Lookup(context.Background(), "app1001", env)
	if !errors.Is(err, model.ErrNotFound) || group != nil {
		t.Fatalf("env=%s: expected ErrNotFound, got group=%+v err=%v", env, group, err)
	}
}

func jsonHasRegionKey(raw []byte, want string) bool {
	var obj struct {
		RegionKey string `json:"regionKey"`
	}
	return json.Unmarshal(raw, &obj) == nil && obj.RegionKey == want
}

func stringPointer(value string) *string { return &value }

func assertPublicConfigNotFound(t *testing.T, store *Store, env string) {
	t.Helper()
	_, err := store.LookupPublicConfig(context.Background(), "app1001", env)
	if !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("env=%s: expected ErrNotFound for public config, got %v", env, err)
	}
}
