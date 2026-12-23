package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/shared/opsanalytics"
	"hitall.com/middle-platform/shared/signature"
)

type fakeAnalyticsPublisher struct {
	mu      sync.Mutex
	roles   []opsanalytics.RoleMessage
	servers []opsanalytics.ServerMessage
	chats   []opsanalytics.ChatMessage
}

func (f *fakeAnalyticsPublisher) PublishRole(_ context.Context, msg opsanalytics.RoleMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.roles = append(f.roles, msg)
	return nil
}

func (f *fakeAnalyticsPublisher) PublishServer(_ context.Context, msg opsanalytics.ServerMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.servers = append(f.servers, msg)
	return nil
}

func (f *fakeAnalyticsPublisher) PublishChat(_ context.Context, msg opsanalytics.ChatMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chats = append(f.chats, msg)
	return nil
}

type fakeAnalyticsRouteReader struct{ target model.Target }

func (f fakeAnalyticsRouteReader) LookupService(context.Context, string, string, string) (model.Target, error) {
	return f.target, nil
}

type fakeAnalyticsServerRouteReader struct{ route model.ServerEventRoute }

func (f fakeAnalyticsServerRouteReader) LookupServerEvent(context.Context, string, string, string) (model.ServerEventRoute, error) {
	return f.route, nil
}

type noopAnalyticsSender struct{}

func (noopAnalyticsSender) Send(context.Context, string, string, string, []byte) error { return nil }

func TestRoleAnalyticsDecoupledFromEventArchive(t *testing.T) {
	analytics := &fakeAnalyticsPublisher{}
	stageSchema := &eventSchema{Type: "object", Properties: map[string]*eventSchema{"stage_id": {Type: "string"}}}
	chatSchema := &eventSchema{Type: "object", Properties: map[string]*eventSchema{"content": {Type: "string"}}}
	snap := &eventSnapshot{
		definitions: map[string]*eventDefinition{
			"game/role_stage_pass": {
				mode: "schema", enabled: true, schema: stageSchema,
				mappings: map[string]*eventMapping{
					"fangzhou": {event: "stage_pass", enabled: true},
				},
			},
			"game/role_chat": {
				mode: "schema", enabled: true, schema: chatSchema,
				mappings: map[string]*eventMapping{
					"fangzhou": {event: "chat", enabled: true},
				},
			},
		},
	}
	catalog := &EventCatalog{
		ttl: time.Hour,
		load: func(context.Context) (*eventSnapshot, error) {
			return snap, nil
		},
	}
	secret := "game-secret-12345678901234567890"
	svc := &OutboundService{
		Routes: fakeAnalyticsRouteReader{target: model.Target{
			GameID: 100, ChannelAppID: 200, AppID: "app1", Env: "prod",
			GameSecret: secret, AppSecret: "app-secret",
			EventReportChannel: "fangzhou",
			// EventArchive deliberately disabled
		}},
		Sender:       noopAnalyticsSender{},
		EventCatalog: catalog,
		Analytics:    analytics,
	}

	makeReq := func(body []byte) *http.Request {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		nonce := "0123456789abcdef"
		req := httptest.NewRequest(http.MethodPost, "/api/service/prod/app1/events", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-App-Id", "app1")
		req.Header.Set("X-Timestamp", ts)
		req.Header.Set("X-Nonce", nonce)
		req.Header.Set("X-Signature", signature.SignGameRequest([]byte(secret), req.Method, req.URL.EscapedPath(), "app1", ts, nonce, body))
		return req
	}

	nowMS := time.Now().UnixMilli()
	stageBody := []byte(`{"event":"role_stage_pass","event_time_ms":` + strconv.FormatInt(nowMS, 10) + `,"ext":{"stage_id":"105"}}`)
	if err := svc.ReportEvent(makeReq(stageBody), "prod", "app1", stageBody); err != nil {
		t.Fatalf("role_stage_pass failed: %v", err)
	}
	chatBody := []byte(`{"event":"role_chat","event_time_ms":` + strconv.FormatInt(nowMS, 10) + `,"ext":{"content":"hi"}}`)
	if err := svc.ReportEvent(makeReq(chatBody), "prod", "app1", chatBody); err != nil {
		t.Fatalf("role_chat failed: %v", err)
	}

	analytics.mu.Lock()
	defer analytics.mu.Unlock()
	if len(analytics.roles) != 1 {
		t.Fatalf("got %d role analytics messages, want 1 (skipping role_chat)", len(analytics.roles))
	}
	got := analytics.roles[0]
	if got.GameID != 100 || got.ChannelAppID != 200 || got.Env != "prod" || got.EventType != "role_stage_pass" {
		t.Fatalf("unexpected role analytics message: %+v", got)
	}
	if len(analytics.chats) != 1 || analytics.chats[0].GameID != 100 || analytics.chats[0].ChannelAppID != 200 || analytics.chats[0].Env != "prod" {
		t.Fatalf("expected 1 chat analytics message, got %+v", analytics.chats)
	}
}

func TestServerOnlineAnalyticsEmitsOnceBeforeFanout(t *testing.T) {
	analytics := &fakeAnalyticsPublisher{}
	route := model.ServerEventRoute{
		GameID: 10, RegionID: 20, ServerGroupID: 30,
		Env: "prod", GameSecret: "game-secret-12345678901234567890",
		Targets: []model.ServerEventTarget{
			{ChannelAppID: 1, AppCode: "app1", AppStatus: 1, GlobalEnabled: 1, ChannelEnabled: 1, EventReportChannel: "fangzhou", AppSecret: "s1", ConfigValid: true},
			{ChannelAppID: 2, AppCode: "app2", AppStatus: 1, GlobalEnabled: 1, ChannelEnabled: 1, EventReportChannel: "fangzhou", AppSecret: "s2", ConfigValid: true},
			{ChannelAppID: 3, AppCode: "app3", AppStatus: 1, GlobalEnabled: 1, ChannelEnabled: 1, EventReportChannel: "fangzhou", AppSecret: "s3", ConfigValid: true},
		},
	}
	onlineSchema := &eventSchema{Type: "object", Properties: map[string]*eventSchema{
		"server_id":    {Type: "string"},
		"server_name":  {Type: "string"},
		"online_count": {Type: "integer"},
	}}
	snap := &eventSnapshot{
		definitions: map[string]*eventDefinition{
			"server/server_online": {
				mode: "schema", enabled: true, schema: onlineSchema,
				mappings: map[string]*eventMapping{
					"fangzhou": {event: "online", enabled: true},
				},
			},
		},
	}
	catalog := &EventCatalog{
		ttl: time.Hour,
		load: func(context.Context) (*eventSnapshot, error) {
			return snap, nil
		},
	}
	svc := &OutboundService{
		ServerEventRoutes: fakeAnalyticsServerRouteReader{route: route},
		Sender:            noopAnalyticsSender{},
		EventCatalog:      catalog,
		Analytics:         analytics,
	}

	nowMS := time.Now().UnixMilli()
	input := model.ServerEventRequest{
		GameCode: "xl", RegionCode: "cn", ServerGroupCode: "prod",
		Event: "server_online", EventTimeMS: &nowMS,
		Ext: json.RawMessage(`{"server_id":"1","server_name":"S1","online_count":123}`),
	}
	rawBody, _ := json.Marshal(input)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := "0123456789abcdef"
	req := httptest.NewRequest(http.MethodPost, "/api/service/events/server", strings.NewReader(string(rawBody)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Game-Code", "xl")
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", signature.SignGameBodyRequest([]byte(route.GameSecret), req.Method, req.URL.EscapedPath(), ts, nonce, rawBody))

	report, err := svc.ReportServerEvent(req, input, rawBody)
	if err != nil {
		t.Fatalf("ReportServerEvent failed: %v", err)
	}
	if report.Total != 3 || report.Success != 3 {
		t.Fatalf("unexpected fanout report: %+v", report)
	}

	analytics.mu.Lock()
	defer analytics.mu.Unlock()
	if len(analytics.servers) != 1 {
		t.Fatalf("expected exactly 1 pre-fanout server analytics event, got %d", len(analytics.servers))
	}
	got := analytics.servers[0]
	if got.GameID != 10 || got.RegionID != 20 || got.ServerGroupID != 30 || got.EventType != "server_online" {
		t.Fatalf("unexpected server analytics message: %+v", got)
	}
}
