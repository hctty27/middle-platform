package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/auth"
	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/shared/signature"
	archivepolicy "hitall.com/middle-platform/shared/eventarchive"
)

type fakeOutboundRoutes struct {
	code               string
	enabled            bool
	eventReportChannel string
	policy archivepolicy.Policy
}

func (r *fakeOutboundRoutes) LookupService(_ context.Context, appID, env, code string) (model.Target, error) {
	r.code = code
	if !r.enabled {
		return model.Target{}, model.ErrDisabled
	}
	return model.Target{AppID: appID, Env: env, ChannelAppID: 42, EventArchive:r.policy, GameSecret: "game-secret", AppSecret: "platform-secret", EventReportChannel: r.eventReportChannel}, nil
}

type fakePlatformSender struct {
	calls                     int
	code, appID, secret, body string
	err                       error
}

func (s *fakePlatformSender) Send(_ context.Context, code, appID, secret string, body []byte) error {
	s.calls++
	s.code, s.appID, s.secret, s.body = code, appID, secret, string(body)
	return s.err
}

func TestOutboundServiceChecksSignatureAndSwitch(t *testing.T) {
	routes := &fakeOutboundRoutes{enabled: true, eventReportChannel: "fangzhou"}
	sender := &fakePlatformSender{}
	svc := &OutboundService{Routes: routes, Sender: sender}
	for _, tc := range []struct {
		code string
		body string
		want string
	}{
		{"event_report", `{"event":"role_login","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"role","original_server_id":"s1","original_server_name":"server"}}}`, `{"event":"login","ext":{"areaId":"s1","areaName":"server","loginTime":1793700000123,"offlineTime":0,"openId":"u1","roleId":"r1","roleName":"role","timestamp":1793700000}}`},
		{"subscribe_message", ` {"templateId":"tpl","snOpenId":"u1","content":{"thing1":{"value":"礼包"}}} `, ` {"templateId":"tpl","snOpenId":"u1","content":{"thing1":{"value":"礼包"}}} `},
	} {
		body := []byte(tc.body)
		req := httptest.NewRequest(http.MethodPost, "/api/service/events/test", nil)
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		nonce := "0011223344556677"
		sig := signature.SignGameRequest([]byte("game-secret"), req.Method, req.URL.EscapedPath(), "110006", ts, nonce, body)
		req.Header.Set("x-app-id", "110006")
		req.Header.Set("x-timestamp", ts)
		req.Header.Set("x-nonce", nonce)
		req.Header.Set("x-signature", sig)
		invoke := func(r *http.Request, env, appID string, body []byte) error {
			return svc.ReportEvent(r, env, appID, body)
		}
		if tc.code == "subscribe_message" {
			invoke = svc.SendSubscribe
		}
		if err := invoke(req, "test", "110006", body); err != nil {
			t.Fatalf("%s 签名合法但调用失败: %v", tc.code, err)
		}
		if routes.code != tc.code || sender.code != tc.code || sender.secret != "platform-secret" ||
			sender.body != tc.want {
			t.Fatalf("路由或密钥错误: %+v %+v", routes, sender)
		}
		routes.enabled = false
		previous := sender.calls
		if err := invoke(req, "test", "110006", body); err != model.ErrDisabled {
			t.Fatalf("%s 开关关闭未拒绝: %v", tc.code, err)
		}
		if sender.calls != previous {
			t.Fatal("关闭服务后仍转发")
		}
		routes.enabled = true
		req.Header.Set("x-signature", "0000000000000000000000000000000000000000")
		if err := invoke(req, "test", "110006", body); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatalf("%s 篡改签名未被拒绝: %v", tc.code, err)
		}
	}
}

func TestChatSignedOriginalBodyAndTrustedRoute(t *testing.T) {
	body := standardizeLegacyTestBody(chatBody("private", `"recipient":`+recipient))
	routes := &fakeOutboundRoutes{enabled: true, eventReportChannel: "fangzhou"}
	sender := &fakePlatformSender{}
	svc := &OutboundService{Routes: routes, Sender: sender}
	req := httptest.NewRequest(http.MethodPost, "/api/service/events/test", nil)
	ts, nonce := strconv.FormatInt(time.Now().Unix(), 10), "0011223344556677"
	req.Header.Set("x-app-id", "110006")
	req.Header.Set("x-timestamp", ts)
	req.Header.Set("x-nonce", nonce)
	req.Header.Set("x-signature", signature.SignGameRequest([]byte("game-secret"), req.Method, req.URL.EscapedPath(), "110006", ts, nonce, body))
	if err := svc.ReportEvent(req, "test", "110006", body); err != nil {
		t.Fatal(err)
	}
	if sender.calls != 1 || !strings.Contains(sender.body, `"chatType":"4"`) || strings.Contains(sender.body, `"chat_type":"private"`) {
		t.Fatal("trusted route did not adapt chat")
	}
	if err := svc.ReportEvent(req, "test", "110006", append(body, ' ')); !errors.Is(err, auth.ErrUnauthorized) || sender.calls != 1 {
		t.Fatal("modified signed body was forwarded")
	}
	routes.eventReportChannel = ""
	if err := svc.ReportEvent(req, "test", "110006", body); err != model.ErrInvalidConfig || sender.calls != 1 {
		t.Fatal("unconfigured route forwarded chat")
	}
}

func TestOutboundPayloadTypeContract(t *testing.T) {
	var out struct {
		OpenID     string `json:"open_id"`
		TemplateID string `json:"tpl_id"`
		Data       string `json:"data"`
	}
	if err := json.Unmarshal([]byte(`{"open_id":"u1","tpl_id":"tpl","data":"{}"}`), &out); err != nil || out.Data != "{}" {
		t.Fatalf("订阅消息 data 应保持字符串: %+v %v", out, err)
	}
}


type fakeEventArchiver struct {
	records []EventArchiveRecord
	err     error
}

func (a *fakeEventArchiver) Archive(_ context.Context, record EventArchiveRecord) error {
	a.records = append(a.records, record)
	return a.err
}

func TestOutboundEventArchiveContainsOnlyOriginalPayload(t *testing.T) {
	const raw = `{"event":"role_login","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"role","original_server_id":"s1","original_server_name":"server"}}}`
	routes := &fakeOutboundRoutes{enabled: true, eventReportChannel: "fangzhou",policy:archivepolicy.Policy{Enabled:true,Mode:"all"}}
	sender := &fakePlatformSender{}
	archiver := &fakeEventArchiver{}
	svc := &OutboundService{Routes: routes, Sender: sender, Archiver: archiver}
	body := []byte(raw)
	req := httptest.NewRequest(http.MethodPost, "/api/service/events/test", nil)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := "0011223344556677"
	req.Header.Set("x-app-id", "110006")
	req.Header.Set("x-timestamp", ts)
	req.Header.Set("x-nonce", nonce)
	req.Header.Set("x-signature", signature.SignGameRequest([]byte("game-secret"), req.Method, req.URL.EscapedPath(), "110006", ts, nonce, body))

	if err := svc.ReportEvent(req, "test", "110006", body); err != nil {
		t.Fatal(err)
	}
	if len(archiver.records) != 1 {
		t.Fatalf("archive records = %d, want 1", len(archiver.records))
	}
	record := archiver.records[0]
	if record.ChannelAppID != 42 || record.Env != "test" || record.EventType != "role_login" || string(record.Data) != raw {
		t.Fatalf("unexpected archive record: %+v", record)
	}
	if sender.body == raw {
		t.Fatal("platform payload must still use its mapped format")
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"game-secret", "platform-secret", "x-signature"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("archive leaked secret %q: %s", secret, encoded)
		}
	}
}

func TestOutboundEventArchiveFailureDoesNotPreventPlatformDelivery(t *testing.T) {
	const raw = `{"event":"role_login","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"role","original_server_id":"s1","original_server_name":"server"}}}`
	routes := &fakeOutboundRoutes{enabled: true, eventReportChannel: "fangzhou",policy:archivepolicy.Policy{Enabled:true,Mode:"all"}}
	sender := &fakePlatformSender{err: errors.New("platform unavailable")}
	archiver := &fakeEventArchiver{err: errors.New("nats unavailable")}
	svc := &OutboundService{Routes: routes, Sender: sender, Archiver: archiver}
	body := []byte(raw)
	req := httptest.NewRequest(http.MethodPost, "/api/service/events/test", nil)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := "0011223344556677"
	req.Header.Set("x-app-id", "110006")
	req.Header.Set("x-timestamp", ts)
	req.Header.Set("x-nonce", nonce)
	req.Header.Set("x-signature", signature.SignGameRequest([]byte("game-secret"), req.Method, req.URL.EscapedPath(), "110006", ts, nonce, body))

	if err := svc.ReportEvent(req, "test", "110006", body); !errors.Is(err,sender.err) || sender.calls!=1 {
		t.Fatal("archive failure must not replace platform result or prevent platform delivery")
	}
	if len(archiver.records) != 1 || archiver.records[0].EventType != "role_login" || string(archiver.records[0].Data) != raw {
		t.Fatalf("platform failure was not archived: %+v", archiver.records)
	}
	sender.err = nil
	if err := svc.ReportEvent(req, "test", "110006", body); err != nil || sender.calls != 2 {
		t.Fatalf("archive failure changed successful platform result: %v", err)
	}
}

func TestArchiveSelectionAndMissingPublisher(t *testing.T) {
	const raw = `{"event":"role_login","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"role","original_server_id":"s1","original_server_name":"server"}}}`
	routes := &fakeOutboundRoutes{enabled:true,eventReportChannel:"fangzhou",policy:archivepolicy.Policy{Enabled:true,Mode:"selected",EventTypes:[]string{"pay"}}}
	sender:=&fakePlatformSender{}
	archive:=&fakeEventArchiver{}
	svc:=&OutboundService{Routes:routes,Sender:sender,Archiver:archive}
	body:=[]byte(raw)
	req:=httptest.NewRequest(http.MethodPost,"/api/service/events/test",nil)
	ts,nonce:=strconv.FormatInt(time.Now().Unix(),10),"0011223344556677"
	req.Header.Set("x-app-id","110006")
	req.Header.Set("x-timestamp",ts)
	req.Header.Set("x-nonce",nonce)
	req.Header.Set("x-signature",signature.SignGameRequest([]byte("game-secret"),req.Method,req.URL.EscapedPath(),"110006",ts,nonce,body))
	if err:=svc.ReportEvent(req,"test","110006",body);err!=nil||len(archive.records)!=0||sender.calls!=1{t.Fatalf("unselected: %v",err)}
	routes.policy.EventTypes=[]string{"role_login"}
	svc.Archiver=nil
	if err:=svc.ReportEvent(req,"test","110006",body);err!=nil||sender.calls!=2{t.Fatalf("missing archive publisher must not affect platform delivery: %v",err)}
}


func TestOutboundEventArchiveSucceedsWithoutPlatformMapping(t *testing.T) {
	const raw = `{"event":"role_login","event_time_ms":1793700000123,"ext":{}}`
	definition := &eventDefinition{
		mode: "schema",
		enabled: true,
		schema: &eventSchema{Type: "object", Properties: map[string]*eventSchema{}},
		mappings: map[string]*eventMapping{
			"mapped": {event: "mapped_login", enabled: true},
		},
	}
	catalog := &EventCatalog{
		ttl: time.Minute,
		load: func(context.Context) (*eventSnapshot, error) {
			return &eventSnapshot{definitions: map[string]*eventDefinition{"game/role_login": definition}}, nil
		},
	}

	for _, channel := range []string{"", "fangzhou", "mapped"} {
		t.Run("channel_"+channel, func(t *testing.T) {
			routes := &fakeOutboundRoutes{
				enabled: true,
				eventReportChannel: channel,
				policy: archivepolicy.Policy{Enabled: true, Mode: "all"},
			}
			sender := &fakePlatformSender{}
			archiver := &fakeEventArchiver{}
			svc := &OutboundService{Routes: routes, Sender: sender, Archiver: archiver, EventCatalog: catalog}
			body := []byte(raw)
			req := httptest.NewRequest(http.MethodPost, "/api/service/events/test", nil)
			ts, nonce := strconv.FormatInt(time.Now().Unix(), 10), "0011223344556677"
			req.Header.Set("x-app-id", "110006")
			req.Header.Set("x-timestamp", ts)
			req.Header.Set("x-nonce", nonce)
			req.Header.Set("x-signature", signature.SignGameRequest([]byte("game-secret"), req.Method, req.URL.EscapedPath(), "110006", ts, nonce, body))

			if err := svc.ReportEvent(req, "test", "110006", body); err != nil {
				t.Fatalf("event report failed for channel %q: %v", channel, err)
			}
			if len(archiver.records) != 1 || archiver.records[0].EventType != "role_login" || string(archiver.records[0].Data) != raw {
				t.Fatalf("expected exactly one archived record: %+v", archiver.records)
			}
			wantCalls := 0
			if channel == "mapped" {
				wantCalls = 1
			}
			if sender.calls != wantCalls {
				t.Fatalf("platform calls = %d, want %d for channel %q", sender.calls, wantCalls, channel)
			}
		})
	}
}
