package query

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/meta"
)

func TestChannelBindingPairs(t *testing.T) {
	f := Filter{GameID: 7, Env: "all", Bindings: metricBindings, Scope: auth.DataScope{GameID: 7, RegionIDs: []int64{12}, ServerGroupIDs: []int64{35}}}
	f.Bindings = append(append([]meta.ChannelBinding{}, f.Bindings...), meta.ChannelBinding{GameID: 8, AppID: 56, GroupID: 35, RegionID: 13, Env: "test"})
	for col, want := range map[string]string{
		"o.original_server_id":             "((o.env = 'prod' AND o.channel_app_id IN (3)) OR (o.env = 'test' AND o.channel_app_id IN (4)))",
		"first_srv":                        "((env = 'prod' AND first_ch IN (3)) OR (env = 'test' AND first_ch IN (4)))",
		"argMinMerge(first_pay_server_id)": "((env = 'prod' AND argMinMerge(first_pay_channel_app_id) IN (3)) OR (env = 'test' AND argMinMerge(first_pay_channel_app_id) IN (4)))",
	} {
		if got := f.ScopeClause(col); got != want {
			t.Fatalf("%s: %s", col, got)
		}
	}
	f.Scope.ServerGroupIDs = nil
	f.Env = "test"
	if f.ScopeClause("original_server_id") != "0" {
		t.Fatal("allowed the same app's test binding")
	}
	f.Env = "prod"
	f.Bindings = nil
	if f.ScopeClause("original_server_id") != "0" || !strings.Contains(f.ScopeClause(""), "region_id IN (12)") {
		t.Fatal("missing bindings must exclude only channel data")
	}
}

func TestQualifiedServerPairs(t *testing.T) {
	a := ServerIdentity{"prod", 12, 32, "1"}
	b := ServerIdentity{"test", 13, 35, "服,2'"}
	if a.Key() != "@srv:prod:12:32:31" {
		t.Fatal(a.Key())
	}
	k, exact, err := ParseServerKey(b.Key())
	if err != nil || !exact || k != b {
		t.Fatalf("invalid roundtrip %v %v", k, err)
	}
	f, err := ParseFilter(url.Values{"game_id": {"7"}, "env": {"all"}, "server_ids": {a.Key() + "," + b.Key()}}, true)
	if err != nil {
		t.Fatal(err)
	}
	f.Bindings = metricBindings
	if got := f.ServerClause("server_id"); !strings.Contains(got, "region_id = 12 AND server_group_id = 32 AND server_id = unhex('31')") || !strings.Contains(got, "env = 'test' AND region_id = 13 AND server_group_id = 35") || strings.Contains(got, "服,") {
		t.Fatal(got)
	}
	if got := f.ServerClause("a.original_server_id"); !strings.Contains(got, "a.env = 'prod' AND a.channel_app_id IN (3) AND a.original_server_id = unhex('31')") || !strings.Contains(got, "a.env = 'test' AND a.channel_app_id IN (4)") || strings.Contains(got, "a.env = 'test' AND a.channel_app_id IN (3)") {
		t.Fatal(got)
	}
	for _, raw := range []string{"@srv:prod:12:32:ffg", "@srv:any:12:32:30", "@srv:prod:12:0:31", "@srv:prod:12:32:"} {
		if _, _, err := ParseServerKey(raw); err == nil {
			t.Fatalf("bad key %s silently accepted", raw)
		}
	}
}

type rankingConn struct {
	driver.Conn
	t *testing.T
}
type rankingRows struct {
	metricTestRows
	kind string
	idx  int
}

func (c rankingConn) Query(_ context.Context, sql string, _ ...any) (driver.Rows, error) {
	switch {
	case strings.Contains(sql, "dwd_game_order"):
		if !strings.Contains(sql, "GROUP BY env, bound_group, original_server_id") || !strings.Contains(sql, "transform(channel_app_id") {
			c.t.Fatal(sql)
		}
		return &rankingRows{kind: "orders"}, nil
	case strings.Contains(sql, "GROUP BY env, region_id, server_group_id, server_id"):
		if strings.Contains(sql, "dwd_server_open") {
			return &rankingRows{kind: "open"}, nil
		}
		return &rankingRows{kind: "online"}, nil
	default:
		c.t.Fatal(sql)
		return nil, nil
	}
}
func (r *rankingRows) Next() bool { r.idx++; return r.idx <= 2 }
func (r *rankingRows) Scan(dst ...any) error {
	group := int64(31 + r.idx)
	*dst[0].(*string) = "prod"
	if r.kind == "orders" {
		*dst[1].(*int64) = group
		*dst[2].(*string) = "1"
		*dst[3].(*uint64) = uint64(r.idx * 100)
		*dst[4].(*uint64) = 1
		return nil
	}
	*dst[1].(*int64) = 12
	*dst[2].(*int64) = group
	*dst[3].(*string) = "1"
	if r.kind == "online" {
		*dst[5].(*uint64) = uint64(r.idx * 10)
	} else {
		*dst[4].(*string) = []string{"", "甲服", "乙服"}[r.idx]
	}
	return nil
}
func TestSameNumberRankings(t *testing.T) {
	f := Filter{GameID: 7, Env: "prod", Bindings: []meta.ChannelBinding{
		{GameID: 7, AppID: 3, Env: "prod", RegionID: 12, GroupID: 32},
		{GameID: 7, AppID: 4, Env: "prod", RegionID: 12, GroupID: 33},
	}}
	s := Service{ch: metricTestDB{rankingConn{t: t}}}
	list, err := s.queryTopServers(context.Background(), f, "2026-12-01", "2026-12-01 11:00:00", "2026-12-01 11:00:00")
	if err != nil || len(list) != 2 || list[0].ServerKey == list[1].ServerKey || list[0].ServerGroupID != 33 || list[0].CCU != 20 || list[0].RevenueCent != 200 || list[0].ServerName != "乙服" || list[1].ServerName != "甲服" || list[1].RevenueCent != 100 {
		t.Fatalf("merged same number: %+v, err %v", list, err)
	}
}

func TestServerRangesAndNaturalHelpers(t *testing.T) {
	f, err := ParseFilter(url.Values{
		"game_id":       {"7"},
		"env":           {"all"},
		"server_ranges": {"prod:12:32:1~100,test:13:35:2~5"},
		"server_ids":    {ServerIdentity{"prod", 12, 32, "s_special"}.Key()},
	}, true)
	if err != nil {
		t.Fatalf("parse server_ranges: %v", err)
	}
	f.Bindings = metricBindings
	if got := f.ServerClause("server_id"); !strings.Contains(got, "env = 'prod' AND region_id = 12 AND server_group_id = 32 AND match(server_id, '^[0-9]+$') AND toUInt64OrZero(server_id) >= 1 AND toUInt64OrZero(server_id) <= 100") || !strings.Contains(got, "env = 'test' AND region_id = 13 AND server_group_id = 35") || !strings.Contains(got, "unhex('735f7370656369616c')") || !strings.Contains(got, " OR ") {
		t.Fatalf("unexpected server_id clause: %s", got)
	}
	if got := f.ServerClause("a.original_server_id"); !strings.Contains(got, "a.env = 'prod' AND a.channel_app_id IN (3) AND match(a.original_server_id, '^[0-9]+$') AND toUInt64OrZero(a.original_server_id) >= 1 AND toUInt64OrZero(a.original_server_id) <= 100") {
		t.Fatalf("unexpected original_server_id clause: %s", got)
	}
	if _, err := ParseFilter(url.Values{"game_id": {"7"}, "server_ranges": {"prod:12:32:10~5"}}, true); err == nil {
		t.Fatal("expected reversed range to fail")
	}
	if _, err := ParseFilter(url.Values{"game_id": {"7"}, "server_ranges": {"prod:12:32:a~b"}}, true); err == nil {
		t.Fatal("expected non-numeric range to fail")
	}
	if got := displayServerName("17", "", ""); got != "17服" {
		t.Fatalf("expected clean fallback without #, got %q", got)
	}
	if compareServerIDNatural("2", "10") >= 0 {
		t.Fatal("expected 2 < 10 in natural order")
	}
	fCache := (&Service{}).buildCacheKey("overview", f)
	fOther := f
	fOther.ServerRanges = []string{"prod:12:32:1~50"}
	if fCache == (&Service{}).buildCacheKey("overview", fOther) {
		t.Fatal("cache key must distinguish server_ranges")
	}
}
