package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/sdk-service/internal/platform"
	"hitall.com/middle-platform/sdk-service/internal/service"
	"hitall.com/middle-platform/shared/signature"
)

type openRoutes struct {
	targets []model.ServerEventTarget
	got [3]string
}

func (f *openRoutes) LookupServerEvent(_ context.Context, game, region, group string) (model.ServerEventRoute, error) {
	f.got = [3]string{game, region, group}
	return model.ServerEventRoute{Env:"test", GameSecret:"game-secret", Targets:f.targets}, nil
}

type openSender struct {
	mu sync.Mutex
	calls map[string]string
	secrets map[string]string
}

func (s *openSender) Send(_ context.Context, code, app, secret string, body []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if code != "event_report" {
		return platform.ErrPublishRejected
	}
	s.calls[app] = string(body)
	s.secrets[app] = secret
	if app == "app-fail" {
		return platform.ErrPublishRejected
	}
	return nil
}

func signedOpen(t *testing.T, body string) *http.Request {
	t.Helper()
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil { t.Fatal(err) }
	req := httptest.NewRequest(http.MethodPost,"/api/service/events/server",strings.NewReader(body))
	ts, nonce := strconv.FormatInt(time.Now().Unix(),10), hex.EncodeToString(random[:])
	req.Header.Set("Content-Type","application/json")
	req.Header.Set("x-timestamp",ts)
	req.Header.Set("x-nonce",nonce)
	req.Header.Set("x-signature",signature.SignGameBodyRequest([]byte("game-secret"),req.Method,req.URL.EscapedPath(),ts,nonce,[]byte(body)))
	return req
}

const serverOpenBody = `{"game_code":"game1","region_code":"region1","server_group_code":"group1","event":"server_open","event_time_ms":1793700000123,"ext":{"server_id":"1001","server_name":"一区","server_open_type":1}}`

func TestServerOpenSignedFanout(t *testing.T) {
	target := func(code, channel string) model.ServerEventTarget {
		return model.ServerEventTarget{AppCode:code,AppStatus:1,GlobalEnabled:1,ChannelEnabled:1,ConfigValid:true,EventReportChannel:channel,AppSecret:code+"-secret"}
	}
	disabled := target("disabled","wanxin")
	disabled.ChannelEnabled = 0
	missingSecret := target("missing","wanxin")
	missingSecret.AppSecret = ""
	routes := &openRoutes{targets:[]model.ServerEventTarget{target("app-ok","wanxin"),target("app-fail","wanxin"),target("fangzhou","fangzhou"),disabled,missingSecret}}
	sender := &openSender{calls:map[string]string{},secrets:map[string]string{}}
	outbound := &service.OutboundService{ServerEventRoutes:routes,Sender:sender}
	handler := RouterWithPublishers(&fakeChecker{},fakeDB{},nil,nil,nil,outbound,nil)
	req := signedOpen(t,serverOpenBody)
	headers := req.Header.Clone()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec,req)
	var result struct { Code int; Data model.ServerEventReport }
	if err := json.Unmarshal(rec.Body.Bytes(),&result); err != nil { t.Fatal(err) }
	if rec.Code != 502 || result.Code != 502 || result.Data.Total != 5 || result.Data.Success != 1 || result.Data.Failed != 2 || result.Data.Skipped != 2 {
		t.Fatalf("unexpected response: %d %s",rec.Code,rec.Body)
	}
	if routes.got != [3]string{"game1","region1","group1"} || len(sender.calls) != 2 { t.Fatalf("unexpected routing: %v / %v",routes.got,sender.calls) }
	for _, app := range []string{"app-ok", "app-fail"} {
		var event struct { Event string; Ext map[string]any }
		if err := json.Unmarshal([]byte(sender.calls[app]),&event); err != nil { t.Fatal(err) }
		_, hasExtInfo := event.Ext["ext_info"]
		if event.Event != "open_server_notice" || len(event.Ext) != 5 || hasExtInfo ||
			event.Ext["server_id"] != "1001" || event.Ext["server_name"] != "一区" ||
			event.Ext["server_open_type"] != float64(1) ||
			event.Ext["event_time"] != "1793700000123" || event.Ext["timestamp"] != float64(1793700000) ||
			sender.secrets[app] != app+"-secret" {
			t.Fatalf("incorrect platform message: %v",event)
		}
	}
	replay := httptest.NewRequest(http.MethodPost,"/api/service/events/server",strings.NewReader(serverOpenBody))
	replay.Header = headers
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec,replay)
	if rec.Code != 401 { t.Fatalf("replay accepted: %d %s",rec.Code,rec.Body) }
	tampered := signedOpen(t,serverOpenBody)
	tampered.Header.Set("x-signature",strings.Repeat("0",64))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec,tampered)
	if rec.Code != 401 { t.Fatalf("bad signature accepted: %d %s",rec.Code,rec.Body) }
}


func TestServerOpenTypeManualIsForwardedAsInteger(t *testing.T) {
	body := strings.Replace(serverOpenBody, `"server_open_type":1`, `"server_open_type":2`, 1)
	routes := &openRoutes{targets: []model.ServerEventTarget{{
		AppCode: "app-ok", AppStatus: 1, GlobalEnabled: 1, ChannelEnabled: 1,
		ConfigValid: true, EventReportChannel: "wanxin", AppSecret: "secret",
	}}}
	sender := &openSender{calls: map[string]string{}, secrets: map[string]string{}}
	outbound := &service.OutboundService{ServerEventRoutes: routes, Sender: sender}
	handler := RouterWithPublishers(&fakeChecker{}, fakeDB{}, nil, nil, nil, outbound, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, signedOpen(t, body))
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected response: %d %s", rec.Code, rec.Body)
	}
	var event struct {
		Event string         `json:"event"`
		Ext   map[string]any `json:"ext"`
	}
	if err := json.Unmarshal([]byte(sender.calls["app-ok"]), &event); err != nil {
		t.Fatal(err)
	}
	if event.Event != "open_server_notice" || event.Ext["server_open_type"] != float64(2) {
		t.Fatalf("manual open type was not forwarded as integer: %v", event)
	}
}

func TestServerOpenTypeDefaultsToManualWhenOmitted(t *testing.T) {
	body := strings.Replace(serverOpenBody, `,"server_open_type":1`, "", 1)
	routes := &openRoutes{targets: []model.ServerEventTarget{{
		AppCode: "app-ok", AppStatus: 1, GlobalEnabled: 1, ChannelEnabled: 1,
		ConfigValid: true, EventReportChannel: "wanxin", AppSecret: "secret",
	}}}
	sender := &openSender{calls: map[string]string{}, secrets: map[string]string{}}
	outbound := &service.OutboundService{ServerEventRoutes: routes, Sender: sender}
	handler := RouterWithPublishers(&fakeChecker{}, fakeDB{}, nil, nil, nil, outbound, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, signedOpen(t, body))
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected response: %d %s", rec.Code, rec.Body)
	}
	var event struct {
		Event string         `json:"event"`
		Ext   map[string]any `json:"ext"`
	}
	if err := json.Unmarshal([]byte(sender.calls["app-ok"]), &event); err != nil {
		t.Fatal(err)
	}
	if event.Event != "open_server_notice" || event.Ext["server_open_type"] != float64(2) {
		t.Fatalf("omitted open type did not default to manual type 2: %v", event)
	}
}

func TestServerEventRejectsInvalidEnvelope(t *testing.T) {
	for _, body := range []string{
		strings.Replace(serverOpenBody, `"game_code":"game1"`, `"game_code":"game1","game_code":"other"`, 1),
		strings.Replace(serverOpenBody, `"event":"server_open"`, `"event":"server_open","event":"server_online"`, 1),
		strings.Replace(serverOpenBody, `"game_code":"game1",`, "", 1),
		strings.Replace(serverOpenBody, `"event":"server_open",`, `"env":"prod","event":"server_open",`, 1),
		strings.Replace(serverOpenBody, `"ext":{"server_id":"1001","server_name":"一区","server_open_type":1}`, `"ext":null`, 1),
		`{"game_code":"game1","region_code":"region1","server_group_code":"group1","server_id":"1001","server_name":"一区","open_time":1793700000}`,
		serverOpenBody+"{}",
	} {
		req := signedOpen(t, body)
		if _, _, err := parseServerEvent(httptest.NewRecorder(), req); err == nil {
			t.Fatalf("accepted invalid envelope %s", body)
		}
	}
}

func TestServerEventRejectsUnsupportedAndInvalidPayloadBeforeFanout(t *testing.T) {
	routes := &openRoutes{targets: []model.ServerEventTarget{{AppCode: "app-ok", AppStatus: 1, GlobalEnabled: 1, ChannelEnabled: 1, ConfigValid: true, EventReportChannel: "wanxin", AppSecret: "secret"}}}
	sender := &openSender{calls: map[string]string{}, secrets: map[string]string{}}
	outbound := &service.OutboundService{ServerEventRoutes: routes, Sender: sender}
	handler := RouterWithPublishers(&fakeChecker{}, fakeDB{}, nil, nil, nil, outbound, nil)
	for _, tc := range []struct{ body, message string }{
		{strings.Replace(serverOpenBody, `"server_open"`, `"server_online"`, 1), "不支持的区服事件"},
		{strings.Replace(serverOpenBody, `"server_open"`, `"server_close"`, 1), "不支持的区服事件"},
		{strings.Replace(serverOpenBody, `"event_time_ms":1793700000123`, `"event_time_ms":0`, 1), "区服事件参数不合法"},
		{strings.Replace(serverOpenBody, `"server_open_type":1`, `"server_open_type":null`, 1), "区服事件参数不合法"},
		{strings.Replace(serverOpenBody, `"server_open_type":1`, `"server_open_type":0`, 1), "区服事件参数不合法"},
		{strings.Replace(serverOpenBody, `"server_open_type":1`, `"server_open_type":3`, 1), "区服事件参数不合法"},
		{strings.Replace(serverOpenBody, `"server_open_type":1`, `"server_open_type":"1"`, 1), "区服事件参数不合法"},
		{strings.Replace(serverOpenBody, `"event_time_ms":1793700000123`, `"event_time_ms":1793700000123,"role_id":"forbidden"`, 1), "区服事件参数不合法"},
		{strings.Replace(serverOpenBody, `"event_time_ms":1793700000123`, `"event_time_ms":1,"event_time_ms":2`, 1), "区服事件参数不合法"},
		{strings.Replace(serverOpenBody, `,"event_time_ms":1793700000123`, "", 1), "区服事件参数不合法"},
		{strings.Replace(serverOpenBody, `"server_name":"一区"`, `"server_name":"一区","open_at_ms":1793700000123`, 1), "区服事件参数不合法"},
		{strings.Replace(serverOpenBody, `"server_name":"一区"`, `"server_name":null`, 1), "区服事件参数不合法"},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, signedOpen(t, tc.body))
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), tc.message) || len(sender.calls) != 0 {
			t.Fatalf("invalid event accepted: %d %s, calls=%v", rec.Code, rec.Body, sender.calls)
		}
	}
	// An unknown event with a bad signature must still fail authentication first.
	req := signedOpen(t, strings.Replace(serverOpenBody, `"server_open"`, `"server_online"`, 1))
	req.Header.Set("x-signature", strings.Repeat("0", 64))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 401 || len(sender.calls) != 0 {
		t.Fatalf("invalid signature accepted: %d %s", rec.Code, rec.Body)
	}
}
