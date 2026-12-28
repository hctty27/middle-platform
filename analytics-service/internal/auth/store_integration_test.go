package auth

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/settings"
	"hitall.com/middle-platform/shared/bootstrap"
)

// 仅对已建表、未写入业务数据的专用测试库运行，不能指向线上库。
func TestSSOStoreIntegration(t *testing.T) {
	dsn := os.Getenv("ANALYTICS_SSO_TEST_DSN")
	if dsn == "" {
		t.Skip("set ANALYTICS_SSO_TEST_DSN for disposable SSO database")
	}
	cfg, err := bootstrap.ParseMySQLUTC(dsn)
	if err != nil || !strings.HasPrefix(cfg.DBName, "analytics_sso_test_") {
		t.Fatal("需要 analytics_sso_test_ 前缀的临时库")
	}
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var count int
	check(db.QueryRow(`SELECT COUNT(*) FROM analytics_user`).Scan(&count))
	if count != 0 {
		t.Fatal("测试库必须为空")
	}
	s := NewStore(db, settings.SSO{BootstrapAdminIDs: []int64{101, 103}, Expire: 12 * time.Hour, IdleTimeout: 2 * time.Hour})
	check(s.Check(ctx))
	login := func(id int64, key string) error {
		return s.Login(ctx, Profile{ID: id, Username: "test", Name: "测试"}, digest(key), digest("ticket-"+key), nil)
	}
	check(login(101, "first"))
	check(login(102, "second"))
	admin, err := s.Session(ctx, digest("first"))
	check(err)
	if !admin.Can("users.manage") || !admin.AllGames {
		t.Fatal("bootstrap admin missing")
	}
	u, err := s.Session(ctx, digest("second"))
	check(err)
	if u.Status != "pending" || len(u.Permissions) != 0 {
		t.Fatal("unexpected automatic grants")
	}
	if !errors.Is(s.Change(ctx, admin, admin.ID, Change{Action: "status", Status: "disabled"}), ErrLastAdmin) {
		t.Fatal("disabled last administrator")
	}
	grant := Change{Action: "permissions", Grant: Grant{Role: Operator, AllowedGameIDs: []int64{30, 20}}}
	check(s.Change(ctx, admin, u.ID, grant))
	u, err = s.Session(ctx, digest("second"))
	check(err)
	if !u.Can("report.export") || u.Can("raw.export") || !slices.Equal(u.AllowedGameIDs, []int64{20, 30}) {
		t.Fatal("grant not visible in existing session")
	}
	if s.Login(ctx, Profile{ID: 102, Username: "changed"}, digest("other"), digest("ticket-second"), nil) == nil {
		t.Fatal("ticket replayed")
	}
	check(s.Change(ctx, admin, u.ID, Change{Action: "revoke"}))
	expired := func(key string) {
		t.Helper()
		if _, err := s.Session(ctx, digest(key)); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("expected invalid session: %v", err)
		}
	}
	expired("second")
	check(login(102, "third"))
	check(s.Logout(ctx, digest("third"), u))
	expired("third")
	check(login(102, "idle"))
	_, err = db.Exec(`UPDATE analytics_auth_session SET last_active_at=NOW()-INTERVAL 3 HOUR WHERE session_hash=?`, digest("idle"))
	check(err)
	expired("idle")
	check(login(102, "fourth"))
	check(s.Change(ctx, admin, u.ID, Change{Action: "status", Status: "disabled"}))
	expired("fourth")
	if !errors.Is(login(102, "locked"), ErrDenied) {
		t.Fatal("local disable ignored")
	}
	check(s.Change(ctx, admin, u.ID, Change{Action: "status", Status: "active"}))
	check(login(102, "fifth"))
	check(login(102, "sixth"))
	_, err = db.Exec(`INSERT INTO analytics_mcp_key (name,key_prefix,key_hash,allowed_game_ids_json,created_by) VALUES ('personal','abc',REPEAT('a',64),'[]','sso:102'),('service','def',REPEAT('b',64),'[]','middle-platform-admin')`)
	check(err)
	e := Event{ID: "01901234-1234-7123-8123-123456789abc", Type: "user_banned", Time: 1720000000}
	e.Data.UserID = 102
	e.Data.Reason = "resigned"
	check(s.Ban(ctx, e))
	check(s.Ban(ctx, e))
	expired("fifth")
	expired("sixth")
	if !errors.Is(login(102, "seventh"), ErrDenied) {
		t.Fatal("banned user logged back in")
	}
	check(db.QueryRow(`SELECT COUNT(*) FROM analytics_mcp_key WHERE enabled=1 AND created_by='middle-platform-admin' OR enabled=0 AND created_by='sso:102'`).Scan(&count))
	if count != 2 {
		t.Fatal("wrong key revoked")
	}
	e.ID = "01901234-1234-7123-8123-123456789abd"
	e.Data.UserID = 103
	check(s.Ban(ctx, e))
	if !errors.Is(login(103, "eighth"), ErrDenied) {
		t.Fatal("pre-login ban was overwritten by bootstrap")
	}
	logs, err := s.Audits(ctx)
	check(err)
	n := 0
	for _, a := range logs {
		if a.Action == "user_banned" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("expected two distinct events, got %d", n)
	}
}
