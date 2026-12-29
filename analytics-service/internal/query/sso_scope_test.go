package query

import (
	"net/url"
	"strings"
	"testing"

	"hitall.com/middle-platform/analytics-service/internal/auth"
)

func TestDataScopeFilters(t *testing.T) {
	f, err := ParseFilter(url.Values{"game_id": {"4"}, "region_ids": {"1,2,2"}, "server_group_ids": {"100,200"}}, true)
	if err != nil || len(f.RegionIDs) != 2 || len(f.ServerGroupIDs) != 2 {
		t.Fatalf("bad scope: %+v %v", f, err)
	}
	p := auth.Principal{User: &auth.User{Status: "active", SSOStatus: "normal", DataScopes: []auth.DataScope{{GameID: 4, RegionIDs: []int64{1}, ServerGroupIDs: []int64{200}}}}, AllowedGameIDs: []int64{4, 5}}
	if f.Authorize(p, nil) == nil {
		t.Fatal("unverified selection permitted")
	}
	f = Filter{GameID: 4}
	if err := f.Authorize(p, nil); err != nil {
		t.Fatal(err)
	}
	if f.Env != "prod" || f.ScopeClause("o.original_server_id") != "0" || !strings.Contains(f.ScopeClause(""), "region_id IN (1) OR server_group_id IN (200)") {
		t.Fatal("missing mixed scope or unsafe default")
	}
	f = Filter{GameID: 5, Env: "all"}
	if f.Authorize(p, nil) != nil || f.Scope.Restricted() {
		t.Fatal("whole-game grant changed")
	}
}

func TestSSOGamesDefaultDeny(t *testing.T) {
	p := auth.Principal{User: &auth.User{Status: "active", SSOStatus: "normal", Role: auth.Viewer}}
	if CheckGameAccess(p, 1) == nil || CheckGameAccess(p, 0) == nil {
		t.Fatal("empty SSO scope must not grant access")
	}
	p.AllowedGameIDs = []int64{2}
	if CheckGameAccess(p, 2) != nil || CheckGameAccess(p, 3) == nil {
		t.Fatal("wrong game scope")
	}
	p.User.AllGames = true
	if CheckGameAccess(p, 3) != nil {
		t.Fatal("explicit all-games did not apply")
	}
	p.User.SSOStatus = "resigned"
	if CheckGameAccess(p, 2) == nil {
		t.Fatal("resigned user retained access")
	}
	if CheckGameAccess(auth.Principal{}, 1) != nil {
		t.Fatal("legacy scope changed")
	}
}
