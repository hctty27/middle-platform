package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestCreateChannelAppServiceDefaultsMySQL(t *testing.T) {
	dsn := os.Getenv("TEST_SDK_ADMIN_DB_DSN")
	if dsn == "" {
		t.Skip("TEST_SDK_ADMIN_DB_DSN not configured")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Temporary tables shadow persistent tables only on this connection.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	for _, stmt := range []string{
		`CREATE TEMPORARY TABLE config_revision (id BIGINT PRIMARY KEY, revision BIGINT) ENGINE=InnoDB`,
		`INSERT INTO config_revision VALUES (1, 0)`,
		`CREATE TEMPORARY TABLE config_node (id BIGINT PRIMARY KEY, node_type VARCHAR(20)) ENGINE=InnoDB`,
		`INSERT INTO config_node VALUES (1, 'game')`,
		`CREATE TEMPORARY TABLE sdk_channel_app (
			id BIGINT AUTO_INCREMENT PRIMARY KEY, game_id BIGINT, code VARCHAR(128) UNIQUE,
			name VARCHAR(128), status TINYINT, config JSON, remark VARCHAR(500),
			prod_server_group_id BIGINT, test_server_group_id BIGINT,
			created_at DATETIME(3), updated_at DATETIME(3)
		) ENGINE=InnoDB`,
		`CREATE TEMPORARY TABLE sdk_event_platform (code VARCHAR(64) COLLATE utf8mb4_bin PRIMARY KEY,name VARCHAR(128),enabled TINYINT)`,
		`INSERT INTO sdk_event_platform VALUES ('new_platform','新平台',1),('paused','暂停平台',0)`,
		`CREATE TEMPORARY TABLE sdk_service (id BIGINT PRIMARY KEY, enabled TINYINT) ENGINE=InnoDB`,
		`INSERT INTO sdk_service VALUES (1, 1), (2, 0)`,
		`CREATE TEMPORARY TABLE sdk_service_channel (
			service_id BIGINT, channel_app_id BIGINT, env VARCHAR(16), enabled TINYINT, config JSON,
			created_at DATETIME, updated_at DATETIME, UNIQUE KEY (service_id, channel_app_id, env),
			CHECK (service_id <> 3)
		) ENGINE=InnoDB`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	registerAdminRoutes(mux, db)
	create := func(code string, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		body := `{"gameId":1,"code":"` + code + `","name":"App","status":1,"config":"{}"}`
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sdk/admin/channel-apps", strings.NewReader(body)))
		if rec.Code != wantStatus {
			t.Fatalf("create %s: status %d, body %s", code, rec.Code, rec.Body.String())
		}
		return rec
	}
	var app channelApp
	if err := json.Unmarshal(create("new", http.StatusCreated).Body.Bytes(), &app); err != nil || app.ID == 0 {
		t.Fatalf("decode new channel: %+v, %v", app, err)
	}
	var amountCheck string
	if err := db.QueryRow("SELECT JSON_UNQUOTE(JSON_EXTRACT(config, '$.amountCheck')) FROM sdk_channel_app WHERE id=?", app.ID).Scan(&amountCheck); err != nil || amountCheck != "true" {
		t.Fatalf("default amountCheck: %q %v", amountCheck, err)
	}
	for _,tc:=range []struct{code,platform string;status int}{
		{"dynamic","new_platform",201},{"paused-app","paused",201},{"unknown","unknown",400},
	}{
		config,_:=json.Marshal(map[string]string{"eventReportChannel":tc.platform})
		body,_:=json.Marshal(map[string]any{"gameId":1,"code":tc.code,"name":"App","status":1,"config":string(config)})
		rec:=httptest.NewRecorder()
		mux.ServeHTTP(rec,httptest.NewRequest(http.MethodPost,"/api/sdk/admin/channel-apps",strings.NewReader(string(body))))
		if rec.Code!=tc.status{t.Fatalf("dynamic %s: %d %s",tc.code,rec.Code,rec.Body)}
		if rec.Code==201 {
			var item channelApp
			if err:=json.Unmarshal(rec.Body.Bytes(),&item);err!=nil{t.Fatal(err)}
			if _,err:=db.Exec("DELETE FROM sdk_service_channel WHERE channel_app_id=?",item.ID);err!=nil{t.Fatal(err)}
			if _,err:=db.Exec("DELETE FROM sdk_channel_app WHERE id=?",item.ID);err!=nil{t.Fatal(err)}
		}
	}
	rec:=httptest.NewRecorder()
	mux.ServeHTTP(rec,httptest.NewRequest(http.MethodGet,"/api/sdk/admin/config-schema/channel_app",nil))
	if rec.Code!=200 || !strings.Contains(rec.Body.String(),"new_platform") || !strings.Contains(rec.Body.String(),"暂停平台（已停用）"){t.Fatalf("dynamic schema: %d %s",rec.Code,rec.Body)}
	var total, defaults int
	err = db.QueryRow(`SELECT COUNT(*), SUM(env IN ('test','prod') AND enabled=1 AND JSON_TYPE(config)='OBJECT' AND JSON_LENGTH(config)=0)
		FROM sdk_service_channel WHERE channel_app_id=?`, app.ID).Scan(&total, &defaults)
	if err != nil || total != 4 || defaults != 4 {
		t.Fatalf("expected four default bindings, got %d total and %d defaults: %v", total, defaults, err)
	}

	if _, err := db.Exec(`INSERT INTO sdk_service VALUES (3, 1)`); err != nil {
		t.Fatal(err)
	}
	create("must-rollback", http.StatusInternalServerError)
	var remainingApps, remainingBindings int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sdk_channel_app WHERE code='must-rollback'`).Scan(&remainingApps); err != nil || remainingApps != 0 {
		t.Fatalf("failed creation left %d apps: %v", remainingApps, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM sdk_service_channel WHERE channel_app_id <> ?`, app.ID).Scan(&remainingBindings); err != nil || remainingBindings != 0 {
		t.Fatalf("failed creation left %d bindings: %v", remainingBindings, err)
	}
}
