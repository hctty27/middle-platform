package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"hitall.com/middle-platform/sdk-service/internal/model"
)

func TestLookupOutboundRoute(t *testing.T) {
	for _, serviceCode := range []string{"event_report", "subscribe_message"} {
		t.Run(serviceCode, func(t *testing.T) { testLookupOutboundRoute(t, serviceCode) })
	}
}

func testLookupOutboundRoute(t *testing.T, serviceCode string) {
	t.Helper()
	const appConfig = `{"appSecret":"app-secret"}`
	const gameConfig = `{"gameSecret":"game-secret","serviceAdapters":123}`
	for _, tc := range []struct {
		name string
		env  string
		row  []driver.Value
		want error
	}{
		{"ignores unrelated adapter configuration", "test", []driver.Value{appConfig, int64(42), int64(7), gameConfig, int64(1), int64(1)}, nil},
		{"missing environment binding", "prod", nil, model.ErrNotFound},
		{"invalid environment", "invalid", nil, model.ErrNotFound},
		{"legacy environment belongs only at SDK entry", "review", nil, model.ErrNotFound},
		{"global switch off", "test", []driver.Value{appConfig, int64(42), int64(7), gameConfig, int64(0), int64(1)}, func() error { if serviceCode == "event_report" { return nil }; return model.ErrDisabled }()},
		{"channel switch off", "test", []driver.Value{appConfig, int64(42), int64(7), gameConfig, int64(1), int64(0)}, func() error { if serviceCode == "event_report" { return nil }; return model.ErrDisabled }()},
		{"missing app secret", "test", []driver.Value{`{}`, int64(42), int64(7), gameConfig, int64(1), int64(1)}, func() error { if serviceCode == "event_report" { return nil }; return model.ErrInvalidConfig }()},
		{"blank game secret", "test", []driver.Value{appConfig, int64(42), int64(7), `{"gameSecret":" "}`, int64(1), int64(1)}, model.ErrInvalidConfig},
		{"invalid game secret type", "test", []driver.Value{appConfig, int64(42), int64(7), `{"gameSecret":123}`, int64(1), int64(1)}, model.ErrInvalidConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connector := &checkConnector{columns: []string{"config", "channel_app_id", "game_id", "game_config", "global_enabled", "channel_enabled"}}
			if tc.row != nil {
				connector.rows = [][]driver.Value{tc.row}
			}
			db := sql.OpenDB(connector)
			defer db.Close()

			got, err := New(db).LookupService(context.Background(), "app1", tc.env, serviceCode)
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if tc.want == nil && tc.name == "ignores unrelated adapter configuration" && (got.AppID != "app1" || got.Env != tc.env || got.AppSecret != "app-secret" || got.GameSecret != "game-secret" || got.ChannelAppID != 42 || got.GameID != 7 || got.AdapterName != "" || got.RoleQueryURL != "") {
				t.Fatal("unexpected outbound routing fields")
			}
			if tc.env == "invalid" || tc.env == "review" {
				if connector.query != "" {
					t.Fatal("invalid environment reached the database")
				}
				return
			}
			if connector.query != outboundRouteQuery || strings.Contains(connector.query, "rs.config") || strings.Contains(connector.query, "rs.node_id") {
				t.Fatalf("expected outbound query without region config, got %s", connector.query)
			}
			for _, condition := range []string{"sg.game_id=a.game_id", "r.game_id=a.game_id", "r.env_type=?", "ch.env=?", "COALESCE(sv.enabled, 0)", "COALESCE(ch.enabled, 0)"} {
				if !strings.Contains(connector.query, condition) {
					t.Errorf("missing SQL condition %q", condition)
				}
			}
			wantArgs := []string{tc.env, tc.env, serviceCode, tc.env, "app1"}
			if len(connector.args) != len(wantArgs) {
				t.Fatalf("query args = %v, want %v", connector.args, wantArgs)
			}
			for i, want := range wantArgs {
				if connector.args[i].Value != want {
					t.Errorf("query arg %d = %v, want %q", i, connector.args[i].Value, want)
				}
			}
		})
	}
}

func TestOutboundEventReportChannelSharedAcrossEnvironments(t *testing.T) {
	for _, tc := range []struct{ config, env, want string }{
		{`{"appSecret":"app-secret","eventReportChannel":"fangzhou"}`, "prod", "fangzhou"},
		{`{"appSecret":"app-secret","eventReportChannel":"fangzhou"}`, "test", "fangzhou"},
		{`{"appSecret":"app-secret","eventReportChannel":"wanxin"}`, "test", "wanxin"},
		{`{"appSecret":"app-secret","eventReportChannel":123}`, "test", ""},
		{`{"appSecret":"app-secret","eventReportChannel":{"test":"fangzhou"}}`, "test", ""},
		{`{"appSecret":"app-secret"}`, "test", ""},
		{`{"appSecret":"app-secret","chatAdapter":"fangzhou"}`, "test", ""},
		{`{"appSecret":"app-secret","chatAdapter":"fangzhou","eventReportChannel":""}`, "test", ""},
	} {
		connector := &checkConnector{columns: []string{"config", "channel_app_id", "game_id", "game_config", "global_enabled", "channel_enabled"}, rows: [][]driver.Value{{tc.config, int64(42), int64(7), `{"gameSecret":"game-secret"}`, int64(1), int64(1)}}}
		db := sql.OpenDB(connector)
		got, err := New(db).LookupService(context.Background(), "app1", tc.env, "event_report")
		db.Close()
		if err != nil || got.EventReportChannel != tc.want {
			t.Errorf("env %s: adapter %q, error %v", tc.env, got.EventReportChannel, err)
		}
	}
}

func TestLookupRoleQueryKeepsGenericRoute(t *testing.T) {
	const callback = "https://example.com/roles"
	connector := &checkConnector{
		columns: []string{"config", "code", "game_config", "region_config", "global_enabled", "channel_enabled"},
		rows:    [][]driver.Value{{`{"appSecret":"app-secret"}`, "game1", `{"gameSecret":"game-secret"}`, `{"roleQueryUrl":"` + callback + `"}`, int64(1), int64(1)}},
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	got, err := New(db).LookupService(context.Background(), "app1", "test", "role_query")
	if err != nil || got.GameCode != "game1" || got.RoleQueryURL != callback || connector.query != routeQuery {
		t.Fatalf("expected the original role lookup, got error %v and query %s", err, connector.query)
	}
}


func TestLookupOutboundRoutePassesFlagsWithoutEventArchive(t *testing.T) {
	connector := &checkConnector{
		columns: []string{"config", "channel_app_id", "game_id", "game_config", "global_enabled", "channel_enabled"},
		rows: [][]driver.Value{{`{}`, int64(42), int64(7), `{"gameSecret":"game-secret"}`, int64(0), int64(1)}},
	}
	db := sql.OpenDB(connector)
	defer db.Close()

	got, err := New(db).LookupService(context.Background(), "app1", "test", "event_report")
	if err != nil {
		t.Fatalf("event_report route should defer disabled/secret checks to service layer: %v", err)
	}
	if !got.PlatformDisabled || !got.AppSecretMissing || got.ChannelAppID != 42 || got.GameID != 7 || got.GameSecret != "game-secret" {
		t.Fatalf("unexpected event_report route: %+v", got)
	}
}
