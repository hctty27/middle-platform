package query

import (
	"testing"

	"hitall.com/middle-platform/analytics-service/internal/auth"
)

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
