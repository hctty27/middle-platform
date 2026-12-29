package sqlguard

import (
	"strings"
	"testing"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/meta"
)

func TestRegionalViewScope(t *testing.T) {
	scope := Scope{GameID: 9, Bindings: []meta.ChannelBinding{{GameID: 9, RegionID: 21, GroupID: 22, Env: "prod", AppID: 51}, {GameID: 9, RegionID: 31, GroupID: 33, Env: "test", AppID: 53}}, Env: "all", AllowedGameIDs: []int64{9}, DataScope: auth.DataScope{GameID: 9, RegionIDs: []int64{21}, ServerGroupIDs: []int64{33}}, ChannelAppIDs: []int64{51, 53}, ServerIDs: []string{"x'y"}}
	const raw = `WITH roles AS (SELECT * FROM v_roles) SELECT * FROM roles AS r JOIN v_orders AS o ON r.role_id=o.role_id JOIN v_server_open AS s ON s.server_id=o.original_server_id`
	sql, _, err := ValidateAndRewrite(raw, scope, 20)
	if err != nil {
		t.Fatal(err)
	}
	for term, n := range map[string]int{"env IN ('prod','test')": 3, "region_id IN (21) OR server_group_id IN (33)": 1, "env = 'prod' AND channel_app_id IN (51)": 2, "env = 'test' AND channel_app_id IN (53)": 2, "SELECT env, server_id FROM": 0, "channel_app_id IN (51,53)": 2, "unhex('782779')": 3, "x'y": 0} {
		if strings.Count(sql, term) != n {
			t.Errorf("want %d of %s: %s", n, term, sql)
		}
	}
	scope.DataScope.GameID = 10
	if _, _, err := ValidateAndRewrite(raw, scope, 20); err == nil {
		t.Fatal("cross-game scope accepted")
	}
}

func TestMinDateViewInjection(t *testing.T) {
	scope := Scope{GameID: 9, Env: "prod", AllowedGameIDs: []int64{9}, MinDate: "2026-11-15"}
	raw := `SELECT r.role_id, o.paid_amount_yuan, a.stat_date, s.server_name, onl.online_count
FROM v_roles AS r
JOIN v_orders AS o ON r.role_id = o.role_id
JOIN v_daily_activity AS a ON r.open_id = a.open_id
JOIN v_server_open AS s ON s.server_id = r.original_server_id
JOIN v_server_online AS onl ON onl.server_id = r.original_server_id`
	views := append(append([]string(nil), AllowedViews...), OptionalViews...)
	sql, _, err := ValidateAndRewriteWithViews(raw, scope, 20, views)
	if err != nil {
		t.Fatal(err)
	}
	for term, want := range map[string]int{
		"created_date >= toDate('2026-11-15')": 1,
		"paid_date >= toDate('2026-11-15')":    1,
		"stat_date >= toDate('2026-11-15')":    2,
		"v_server_open WHERE game_id = 9 AND env = 'prod') AS s": 1,
	} {
		if strings.Count(sql, term) != want {
			t.Errorf("want %d of %q in:\n%s", want, term, sql)
		}
	}
	scope.MinDate = "2026-11-15' OR 1=1 --"
	if _, _, err := ValidateAndRewrite(raw, scope, 20); err == nil {
		t.Fatal("malformed min date accepted")
	}
}
