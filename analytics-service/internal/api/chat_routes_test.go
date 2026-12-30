package api

import (
	"bytes"
	"encoding/csv"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/query"
)

func TestParseChatListFilterValidation(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	start := now.Add(-2 * time.Hour).Format(time.RFC3339)
	end := now.Format(time.RFC3339)

	// Valid request including shared topbar filters (env=all, regionIds, serverGroupIds, serverIds, serverRanges)
	req := httptest.NewRequest("GET", "/api/analytics/v1/chat/records?gameId=1&env=all&regionIds=3&serverGroupIds=7&serverIds=1,2&serverRanges=prod:3:7:1~10&chatTypes=private,local&channelAppIds=10,11&startTime="+start+"&endTime="+end, nil)
	f, msg := parseChatListFilter(req, false)
	if msg != "" {
		t.Fatalf("unexpected error: %s", msg)
	}
	if f.GameID != 1 || f.Env != "all" || len(f.RegionIDs) != 1 || len(f.ServerGroupIDs) != 1 || len(f.ServerKeys) != 2 || len(f.ServerRanges) != 1 || len(f.ChatTypes) != 2 || len(f.ChannelAppIDs) != 2 {
		t.Fatalf("unexpected filter: %+v", f)
	}

	// Peer role requires roleId
	reqPeer := httptest.NewRequest("GET", "/api/analytics/v1/chat/records?gameId=1&env=prod&peerRoleId=r2&startTime="+start+"&endTime="+end, nil)
	if _, msg := parseChatListFilter(reqPeer, false); msg == "" {
		t.Fatal("expected error when peerRoleId is set without roleId")
	}

	// Range > 7 days rejected
	tooLongStart := now.Add(-8 * 24 * time.Hour).Format(time.RFC3339)
	reqRange := httptest.NewRequest("GET", "/api/analytics/v1/chat/records?gameId=1&env=prod&startTime="+tooLongStart+"&endTime="+end, nil)
	if _, msg := parseChatListFilter(reqRange, false); msg == "" {
		t.Fatal("expected error when time range exceeds 7 days")
	}

	// Export rejects cursor
	cur := encodeChatHistoryCursor(now.UnixMilli(), "0123456789abcdef0123456789abcdef")
	reqExp := httptest.NewRequest("GET", "/api/analytics/v1/chat/records/export?gameId=1&env=prod&cursor="+cur+"&startTime="+start+"&endTime="+end, nil)
	if _, msg := parseChatListFilter(reqExp, true); msg == "" {
		t.Fatal("expected error when export passes cursor")
	}
}

func TestAuthorizeChatScopeAndLookback(t *testing.T) {
	cache := meta.NewCache(nil)
	// Empty cache has no bindings; restricted user should get emptyScope=true when no apps requested.
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, ch.ShanghaiLoc)
	days := 7
	restrictedUser := auth.User{
		Role:            auth.Viewer,
		Features:        []string{auth.FeatureChat},
		Status:          "active",
		SSOStatus:       "normal",
		AllGames:        false,
		AllowedGameIDs:  []int64{1},
		DataScopes:      []auth.DataScope{{GameID: 1, RegionIDs: []int64{10}}},
		MaxLookbackDays: &days,
	}
	p := auth.Principal{Subject: "sso:1", AllowedGameIDs: []int64{1}, User: &restrictedUser}

	// Game not allowed
	fOther := chatRecordFilter{GameID: 99, Env: "prod", HasTimeRange: true, StartTime: now.Add(-time.Hour), EndTime: now}
	if _, err := authorizeChatScope(p, cache, &fOther, now); err == nil {
		t.Fatal("expected forbidden for unauthorized game")
	}

	// Restricted scope with no bindings in prod -> emptyScope=true
	fEmpty := chatRecordFilter{GameID: 1, Env: "prod", HasTimeRange: true, StartTime: now.Add(-time.Hour), EndTime: now}
	empty, err := authorizeChatScope(p, cache, &fEmpty, now)
	if err != nil || !empty {
		t.Fatalf("expected emptyScope=true, err=nil; got empty=%v err=%v", empty, err)
	}

	// Explicit unauthorized channelAppId -> forbidden
	fApp := chatRecordFilter{GameID: 1, Env: "prod", ChannelAppIDs: []int64{123}, HasTimeRange: true, StartTime: now.Add(-time.Hour), EndTime: now}
	if _, err := authorizeChatScope(p, cache, &fApp, now); err == nil || !strings.Contains(err.Error(), query.ErrForbidden.Error()) {
		t.Fatalf("expected forbidden for unauthorized channelAppId, got %v", err)
	}

	// Unrestricted game user querying older than lookback window -> forbidden
	unrestricted := auth.User{
		Role:            auth.Viewer,
		Features:        []string{auth.FeatureChat},
		Status:          "active",
		SSOStatus:       "normal",
		AllGames:        false,
		AllowedGameIDs:  []int64{1},
		MaxLookbackDays: &days,
	}
	p2 := auth.Principal{Subject: "sso:2", AllowedGameIDs: []int64{1}, User: &unrestricted}
	oldStart := now.Add(-10 * 24 * time.Hour)
	fOld := chatRecordFilter{GameID: 1, Env: "prod", HasTimeRange: true, StartTime: oldStart, EndTime: oldStart.Add(time.Hour)}
	if _, err := authorizeChatScope(p2, cache, &fOld, now); err == nil || !strings.Contains(err.Error(), "最近 7 天") {
		t.Fatalf("expected lookback forbidden error, got %v", err)
	}
}

func TestBuildChatQueryAndContextScope(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	f := chatRecordFilter{
		GameID:        2,
		Env:           "prod",
		ChannelAppIDs: []int64{10, 11},
		HasTimeRange:  true,
		StartTime:     now.Add(-time.Hour),
		EndTime:       now,
		Keyword:       "拉人",
	}
	sqlText, args := buildChatQuery("ops_analytics", f, "", 51)
	if !strings.Contains(sqlText, "FROM ops_analytics.dwd_chat_message AS m FINAL") {
		t.Fatalf("unexpected FROM clause: %s", sqlText)
	}
	if !strings.Contains(sqlText, "m.channel_app_id IN (?,?)") {
		t.Fatalf("expected channel_app_id filter: %s", sqlText)
	}
	if !strings.Contains(sqlText, "positionCaseInsensitiveUTF8(m.content,?)>0") {
		t.Fatalf("expected utf8 keyword filter: %s", sqlText)
	}
	if len(args) != 8 {
		t.Fatalf("expected 8 args, got %d (%v)", len(args), args)
	}

	// Verify env=all with per-env scoped bindings never leaks apps across environments.
	fAll := chatRecordFilter{
		GameID:          2,
		Env:             "all",
		UseEnvAppScopes: true,
		EnvAppScopes:    []envAppScope{{Env: "prod", AppIDs: []int64{10}}, {Env: "test", AppIDs: []int64{20}}},
		HasTimeRange:    true,
		StartTime:       now.Add(-time.Hour),
		EndTime:         now,
		ServerKeys:      []string{"@srv:prod:3:7:31"},
		ResolvedBindings: []meta.ChannelBinding{
			{GameID: 2, Env: "prod", RegionID: 3, GroupID: 7, AppID: 10},
			{GameID: 2, Env: "test", RegionID: 4, GroupID: 8, AppID: 20},
		},
	}
	sqlAll, argsAll := buildChatQuery("ops_analytics", fAll, "", 51)
	if !strings.Contains(sqlAll, "((m.env=? AND m.channel_app_id IN (?)) OR (m.env=? AND m.channel_app_id IN (?)))") {
		t.Fatalf("expected per-env app scope clause: %s", sqlAll)
	}
	if !strings.Contains(sqlAll, "((m.env=? AND m.channel_app_id IN (?) AND m.sender_server_id=?))") {
		t.Fatalf("expected scoped server key clause: %s", sqlAll)
	}
	if len(argsAll) != 11 {
		t.Fatalf("expected 11 args, got %d (%v)", len(argsAll), argsAll)
	}

	peerRole := "r2"
	peerSrv := "s2"
	cond, cArgs := chatContextScope(chatRecordRow{
		ChatType:          "private",
		SenderServerID:    "s1",
		SenderRoleID:      "r1",
		RecipientServerID: &peerSrv,
		RecipientRoleID:   &peerRole,
	})
	if !strings.Contains(cond, " OR ") || len(cArgs) != 8 {
		t.Fatalf("expected symmetric private context scope, got %q %v", cond, cArgs)
	}
}

func TestChatRefreshPageAndCSVSanitization(t *testing.T) {
	t0 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	id1 := "00000000000000000000000000000001"
	id2 := "00000000000000000000000000000002"
	rows := []chatRecordRow{
		{ID: id1, CreatedAt: t0.Add(time.Second)},
		{ID: id1, CreatedAt: t0.Add(time.Second)},
		{ID: id2, CreatedAt: t0.Add(2 * time.Second)},
	}
	items, next := chatRefreshPage(chatRecordFilter{Limit: 2, AfterTime: t0, AfterID: id1}, rows)
	if len(items) != 1 || !strings.Contains(next, ".") {
		t.Fatalf("expected deduped replay page with progress cursor, got %d %q", len(items), next)
	}

	var buf bytes.Buffer
	if err := writeChatCSV(&buf, []chatRecordRow{{
		EventTimeMS:      t0.UnixMilli(),
		Env:              "prod",
		ChatType:         "local",
		ChannelAppName:   "官方",
		ChannelAppCode:   "off",
		SenderServerName: "1服",
		SenderServerID:   "1",
		SenderRoleName:   "=cmd()",
		SenderRoleID:     "100",
		SenderOpenID:     "oid",
		Content:          "+1+1",
	}}); err != nil {
		t.Fatalf("writeChatCSV failed: %v", err)
	}
	raw := buf.Bytes()
	if !bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("expected UTF-8 BOM")
	}
	recs, err := csv.NewReader(bytes.NewReader(raw[3:])).ReadAll()
	if err != nil || len(recs) != 2 {
		t.Fatalf("unexpected CSV rows: %v %d", err, len(recs))
	}
	if recs[1][6] != "'=cmd()" || recs[1][14] != "'+1+1" {
		t.Fatalf("CSV formula cells not sanitized: %#v", recs[1])
	}
}
