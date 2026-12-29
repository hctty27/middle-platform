package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/mcpserver"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/query"
	"hitall.com/middle-platform/analytics-service/internal/settings"
	"hitall.com/middle-platform/analytics-service/internal/workspace"
	"hitall.com/middle-platform/shared/bootstrap"
)

// 与 SSO 集成测试使用不同的空用户库，两个包可并行运行。
func TestPersonalMCPIntegration(t *testing.T) {
	dsn := os.Getenv("ANALYTICS_MCP_TEST_DSN")
	if dsn == "" {
		t.Skip("set ANALYTICS_MCP_TEST_DSN for a disposable migrated database")
	}
	cfg, err := bootstrap.ParseMySQLUTC(dsn)
	if err != nil || !strings.HasPrefix(cfg.DBName, "analytics_sso_test_") {
		t.Fatal("需要 analytics_sso_test_ 前缀的临时库")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("mysql", cfg.FormatDSN())
	check(err)
	defer db.Close()
	var n int
	check(db.QueryRow(`SELECT COUNT(*) FROM analytics_user`).Scan(&n))
	if n != 0 {
		t.Fatal("测试库用户必须为空")
	}
	ctx := context.Background()
	sso := settings.SSO{BootstrapAdminIDs: []int64{81}, Expire: time.Hour, IdleTimeout: time.Hour}
	users := auth.NewStore(db, sso)
	check(users.Check(ctx))
	store := mcpserver.NewStore(db, users)
	service := mcpserver.NewService(mcpserver.Config{Enabled: true}, store, nil, nil, nil, nil, nil, nil)
	metaDB, err := sql.Open("mysql", cfg.FormatDSN())
	check(err)
	defer metaDB.Close()
	metaDB.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`CREATE TEMPORARY TABLE config_node (id BIGINT,game_id BIGINT,region_id BIGINT,node_type VARCHAR(20),code VARCHAR(20),name VARCHAR(20),market_type VARCHAR(20),env_type VARCHAR(16),status INT DEFAULT 1)`,
		`INSERT INTO config_node (id,game_id,region_id,node_type,code,name,env_type) VALUES
 (10,NULL,NULL,'game','a','GameA',NULL),(20,NULL,NULL,'game','b','GameB',NULL),
 (11,10,NULL,'region','r1','RegionA','prod'),(12,10,NULL,'region','r2','RegionB','test'),(21,20,NULL,'region','r3','RegionC','prod'),
 (111,10,11,'server_group','a1','GroupA',NULL),(112,10,11,'server_group','a2','GroupB',NULL),(121,10,12,'server_group','t1','GroupT',NULL)`,
		`CREATE TEMPORARY TABLE sdk_channel_app (id BIGINT,game_id BIGINT,code VARCHAR(20),name VARCHAR(20),status INT,prod_server_group_id BIGINT,test_server_group_id BIGINT)`,
		`INSERT INTO sdk_channel_app VALUES (51,10,'app1','one',1,111,121),(52,10,'app2','two',1,112,NULL),(53,20,'app3','three',1,NULL,NULL)`,
	} {
		_, err := metaDB.Exec(stmt)
		check(err)
	}
	cache := meta.NewCache(metaDB)
	check(cache.Refresh(ctx))
	h := Router(auth.NewSSO(sso, users), StatusProvider{Users: users, MCP: service, MCPStore: store, MetaCache: cache, Query: query.NewService(nil, cache), Workspace: workspace.NewStore(db)})
	token := func(id int64) string { return fmt.Sprintf("%064d", id) }
	login := func(id int64) auth.User {
		hash := sha256.Sum256([]byte(token(id)))
		ticket := sha256.Sum256([]byte("ticket" + token(id)))
		check(users.Login(ctx, auth.Profile{ID: id, Username: "test"}, hash[:], ticket[:], nil))
		u, err := users.Session(ctx, hash[:])
		check(err)
		return u
	}
	admin, user := login(81), login(82)
	request := func(actor auth.User, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://local.test/api/analytics/v1/"+path, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: "analytics_session", Value: token(actor.SSOUserID)})
		r.Header.Set("Origin", "https://local.test")
		r.Header.Set("X-Analytics-Request", "1")
		r.Header.Set("X-Analytics-User", fmt.Sprint(actor.SSOUserID))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	want := func(w *httptest.ResponseRecorder, status int) auth.PersonalKeyResult {
		t.Helper()
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("expected protected response %d, got %d", status, w.Code)
		}
		var res struct {
			Data auth.PersonalKeyResult `json:"data"`
		}
		check(json.Unmarshal(w.Body.Bytes(), &res))
		return res.Data
	}
	mine := func() *httptest.ResponseRecorder { return request(user, "POST", "mcp/me", `{"user_id":1}`) }
	grant := func(role string, all bool, ids ...int64) {
		check(users.Change(ctx, admin, user.ID, auth.Change{Action: "permissions", Grant: auth.Grant{Role: role, AllGames: all, AllowedGameIDs: ids}}))
	}
	lookup := func(raw string) mcpserver.APIKey {
		k, err := store.LookupByHash(ctx, mcpserver.HashKey(raw))
		check(err)
		return k
	}
	invalid := func(raw string) {
		t.Helper()
		if k, err := store.LookupByHash(ctx, mcpserver.HashKey(raw)); err == nil && k.Enabled {
			t.Fatal("revoked Key still accepted")
		}
	}
	want(mine(), 403)
	want(request(admin, "POST", "mcp/keys", `{}`), 403)
	want(request(admin, "PUT", fmt.Sprintf("users/%d/permissions", user.ID), `{"role":"viewer","all_games":false}`), 400)
	grant(auth.Viewer, false, 10, 20)
	responses := make(chan *httptest.ResponseRecorder, 6)
	for range cap(responses) {
		go func() { responses <- mine() }()
	}
	var issued auth.PersonalKeyResult
	for range cap(responses) {
		res := want(<-responses, 200)
		if res.RawKey != "" {
			if issued.RawKey != "" {
				t.Fatal("duplicate credential issued")
			}
			issued = res
		}
	}
	if issued.RawKey == "" || issued.Key.Prefix == "" || !strings.HasPrefix(issued.RawKey, issued.Key.Prefix) || want(mine(), 200).RawKey != "" {
		t.Fatal("one-time delivery broken")
	}
	key := lookup(issued.RawKey)
	if key.SSOUserID != 82 || !key.AllowSemanticSQL || key.Role != mcpserver.RoleReadonly || key.AllGames || !slices.Equal(key.AllowedGameIDs, []int64{10, 20}) {
		t.Fatal("wrong initial permissions")
	}
	if _, err = mcpserver.NewStore(db, nil).LookupByHash(ctx, key.KeyHash); !errors.Is(err, mcpserver.ErrNotFound) {
		t.Fatal("personal Key accepted outside SSO")
	}
	if err = store.DeleteKey(ctx, key.ID); !errors.Is(err, mcpserver.ErrNotFound) {
		t.Fatal("legacy endpoint deleted personal key")
	}
	legacy, legacyRaw, err := store.CreateKey(ctx, mcpserver.APIKey{Name: "existing", Enabled: true, CreatedBy: "middle-platform-admin"})
	check(err)
	keys, err := store.ListKeys(ctx)
	check(err)
	if slices.ContainsFunc(keys, func(k mcpserver.APIKey) bool { return k.ID == key.ID }) {
		t.Fatal("personal Key leaked to legacy list")
	}
	{
		perms := fmt.Sprintf("users/%d/permissions", user.ID)
		want(request(user, "PUT", "workspace/sessions/before", `{"game_id":10,"title":"full-game"}`), 200)
		grantBody := `{"role":"viewer","allowed_game_ids":[10],"data_scopes":[{"game_id":10,"server_group_ids":[111]}]}`
		want(request(admin, "PUT", perms, strings.Replace(grantBody, `"server_group_ids":[111]`, `"region_ids":[21]`, 1)), 400)
		want(request(admin, "PUT", perms, strings.Replace(grantBody, "[111]", "[]", 1)), 400)
		want(request(admin, "PUT", perms, grantBody), 200)
		want(request(admin, "PUT", perms, `{"role":"viewer","allowed_game_ids":[10]}`), 403)
		want(request(user, "GET", "workspace/sessions/before?game_id=10", ""), 404)
		want(request(user, "PUT", "workspace/sessions/after", `{"game_id":10,"title":"partial"}`), 200)
		want(request(user, "GET", "workspace/sessions/after?game_id=10", ""), 200)
		check(db.QueryRow(`SELECT count(*) FROM analytics_user_game WHERE user_id=?`, user.ID).Scan(&n))
		if n != 0 {
			t.Fatal("partial grant stored as whole game")
		}
		want(mine(), 200)
		k := lookup(issued.RawKey)
		scope := auth.ScopeFor(k.DataScopes, 10)
		if !slices.Equal(k.AllowedGameIDs, []int64{10}) || !scope.Allows(11, 111) || scope.Allows(11, 0) || scope.Allows(11, 112) {
			t.Fatal("same key failed to narrow to group")
		}
		tree := request(user, "GET", "meta/filters", "")
		want(tree, 200)
		var options struct {
			Data query.FilterOptions `json:"data"`
		}
		check(json.Unmarshal(tree.Body.Bytes(), &options))
		if len(options.Data.Games) != 1 || len(options.Data.Regions) != 1 || len(options.Data.ServerGroups) != 1 || options.Data.ServerGroups[0].ID != 111 {
			t.Fatalf("unexpected tree %+v", options)
		}
		for _, filter := range []string{"server_group_ids=112", "region_ids=12", "region_ids=11&server_group_ids=121", "region_ids=11,21"} {
			want(request(user, "GET", "realtime/overview?game_id=10&"+filter, ""), 403)
		}
		p := auth.Principal{AllowedGameIDs: k.AllowedGameIDs, User: &auth.User{Status: "active", SSOStatus: "normal", AllowedGameIDs: k.AllowedGameIDs, DataScopes: k.DataScopes}}
		f := query.Filter{GameID: 10, RegionIDs: []int64{11}}
		check(f.Authorize(p, cache))
		if f.Env != "prod" || !slices.Equal(f.Scope.ServerGroupIDs, []int64{111}) || len(f.Scope.RegionIDs) != 0 {
			t.Fatal("filtering by parent expanded group")
		}
		f.Env = "all"
		f.ServerIDs = []string{"@srv:prod:11:111:31"}
		check(f.Authorize(p, cache))
		if clause := f.ScopeClause("original_server_id"); clause != "((env = 'prod' AND channel_app_id IN (51)))" {
			t.Fatalf("unexpected prod/test binding: %s", clause)
		}
		for _, other := range []string{"@srv:test:12:121:31", "@srv:prod:11:112:31", "@srv:test:11:111:31"} {
			f.ServerIDs = []string{other}
			if !errors.Is(f.Authorize(p, cache), query.ErrForbidden) {
				t.Fatalf("accepted other group or env: %s", other)
			}
		}
		want(request(admin, "PUT", perms, strings.Replace(grantBody, `"server_group_ids":[111]`, `"region_ids":[11]`, 1)), 200)
		scope = auth.ScopeFor(lookup(issued.RawKey).DataScopes, 10)
		if !scope.Allows(11, 112) || !scope.Allows(11, 113) || scope.Allows(12, 121) {
			t.Fatal("region grant failed")
		}
		want(request(user, "GET", "workspace/sessions/after?game_id=10", ""), 404)
		want(request(admin, "PUT", perms, `{"role":"viewer","allowed_game_ids":[10,20],"data_scopes":[{"game_id":10,"region_ids":[12],"server_group_ids":[111]}]}`), 200)
		mixed := lookup(issued.RawKey)
		partial := auth.ScopeFor(mixed.DataScopes, 10)
		if !slices.Equal(mixed.AllowedGameIDs, []int64{10, 20}) || auth.ScopeFor(mixed.DataScopes, 20).Restricted() || !partial.Allows(12, 121) || !partial.Allows(11, 111) || partial.Allows(11, 112) {
			t.Fatal("mixed grant changed")
		}
		check(db.QueryRow(`SELECT game_id FROM analytics_user_game WHERE user_id=?`, user.ID).Scan(&n))
		if n != 20 {
			t.Fatal("whole-game grant lost")
		}
		want(request(admin, "PUT", perms, `{"role":"operator","all_games":true,"data_scopes":[]}`), 200)
	}
	grant(auth.Operator, true)
	if k := lookup(issued.RawKey); k.Role != mcpserver.RoleMonitorAdmin || !k.AllGames {
		t.Fatal("monitor grant not applied")
	}
	grant(auth.SuperAdmin, true)
	_, manualRaw, err := store.CreateKey(ctx, mcpserver.APIKey{Name: "old manually issued", Enabled: true, CreatedBy: "sso:82"})
	check(err)
	grant(auth.Viewer, false, 30)
	invalid(manualRaw)
	if k := lookup(issued.RawKey); k.Role != mcpserver.RoleReadonly || k.AllGames || !slices.Equal(k.AllowedGameIDs, []int64{30}) {
		t.Fatal("downgrade did not follow user")
	}
	_, err = db.Exec(`DELETE FROM analytics_user_game WHERE user_id=?`, user.ID)
	check(err)
	invalid(issued.RawKey)
	want(mine(), 403)
	grant(auth.Viewer, false, 30)
	reset := func() *httptest.ResponseRecorder {
		return request(user, "POST", "mcp/me/reset", `{"key_prefix":"`+issued.Key.Prefix+`"}`)
	}
	rotated := want(reset(), 200)
	invalid(issued.RawKey)
	want(reset(), 409)
	if k := lookup(rotated.RawKey); k.ID != key.ID {
		t.Fatal("lost stable audit and rate limit identity")
	}
	path := fmt.Sprintf("users/%d/mcp-key", user.ID)
	want(request(admin, "PUT", path, `{"enabled":false}`), 200)
	invalid(rotated.RawKey)
	if res := want(mine(), 200); res.Key.Enabled || res.RawKey != "" {
		t.Fatal("disabled key was reissued")
	}
	want(request(user, "POST", "mcp/me/reset", `{"key_prefix":"`+rotated.Key.Prefix+`"}`), 409)
	want(request(user, "PUT", path, `{"enabled":true}`), 403)
	want(request(admin, "PUT", path, `{"enabled":true}`), 200)
	reopened := want(mine(), 200)
	invalid(rotated.RawKey)
	lookup(reopened.RawKey)
	check(store.InsertAudit(ctx, mcpserver.AuditLog{KeyID: key.ID, SSOUserID: key.SSOUserID, KeyName: key.Name, ToolName: "list_games", Status: "ok"}))
	logs, err := store.ListAudit(ctx, key.ID, 10)
	check(err)
	if len(logs) != 1 || logs[0].SSOUserID != 82 {
		t.Fatal("missing audit attribution")
	}
	check(users.Change(ctx, admin, user.ID, auth.Change{Action: "status", Status: "disabled"}))
	invalid(reopened.RawKey)
	check(users.Change(ctx, admin, user.ID, auth.Change{Action: "status", Status: "active"}))
	invalid(reopened.RawKey)
	check(users.Change(ctx, admin, user.ID, auth.Change{Action: "mcp_key", Enabled: true}))
	last, err := users.PersonalKey(ctx, user, "")
	check(err)
	lookup(last.RawKey)
	e := auth.Event{ID: "01901234-1234-7123-8123-123456789abc", Type: "user_banned", Time: 1720000000}
	e.Data.UserID = 82
	e.Data.Reason = "resigned"
	check(users.Ban(ctx, e))
	invalid(last.RawKey)
	if k := lookup(legacyRaw); k.ID != legacy.ID || !k.Enabled || k.AllowSemanticSQL {
		t.Fatal("legacy service Key changed")
	}
}
