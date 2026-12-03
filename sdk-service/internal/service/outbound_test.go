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
)

type fakeOutboundRoutes struct {
	code               string
	enabled            bool
	eventReportChannel string
}

func (r *fakeOutboundRoutes) LookupService(_ context.Context, appID, env, code string) (model.Target, error) {
	r.code = code
	if !r.enabled {
		return model.Target{}, model.ErrDisabled
	}
	return model.Target{AppID: appID, Env: env, GameSecret: "game-secret", AppSecret: "platform-secret", EventReportChannel: r.eventReportChannel}, nil
}

type fakePlatformSender struct {
	calls                     int
	code, appID, secret, body string
}

func (s *fakePlatformSender) Send(_ context.Context, code, appID, secret string, body []byte) error {
	s.calls++
	s.code, s.appID, s.secret, s.body = code, appID, secret, string(body)
	return nil
}

func TestOutboundServiceChecksSignatureAndSwitch(t *testing.T) {
	routes := &fakeOutboundRoutes{enabled: true,eventReportChannel:"fangzhou"}
	sender := &fakePlatformSender{}
	var schema eventSchema
	if err:=strictEventJSON([]byte(`{"type":"object","additionalProperties":false,"required":["onlineCount"],"properties":{"onlineCount":{"type":"integer"}}}`),&schema);err!=nil{t.Fatal(err)}
	if err:=schema.compile(0);err!=nil{t.Fatal(err)}
	m,err:=compileEventMapping("online",[]byte(`[{"from":"/ext/onlineCount","to":"/ext/onlineCount","required":true}]`));if err!=nil{t.Fatal(err)}
	snapshot:=&eventSnapshot{definitions:map[string]*eventDefinition{"game/online":{mode:"schema",enabled:true,schema:&schema,mappings:map[string]*eventMapping{"fangzhou":m}}}}
	svc := &OutboundService{Routes: routes, Sender: sender,EventCatalog:&EventCatalog{current:snapshot,expires:time.Now().Add(time.Hour)}}
	for _, tc := range []struct {
		code string
		body string
	}{
		{"event_report", `{"event":"online","event_time_ms":1000,"ext":{"onlineCount":1}}`},
		{"subscribe_message", ` {"templateId":"tpl","snOpenId":"u1","content":{"thing1":{"value":"礼包"}}} `},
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
		want:=tc.body
		if tc.code=="event_report"{want=`{"event":"online","ext":{"onlineCount":1}}`}
		if routes.code != tc.code || sender.code != tc.code || sender.secret != "platform-secret" ||
			sender.body != want {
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
	body := chatBody("private", `"recipient":`+recipient)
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

func TestUnknownEventNeverCallsPublisher(t *testing.T){
 routes:=&fakeOutboundRoutes{enabled:true,eventReportChannel:"fangzhou"}
 sender:=&fakePlatformSender{}
 catalog:=&EventCatalog{current:&eventSnapshot{definitions:map[string]*eventDefinition{}},expires:time.Now().Add(time.Hour)}
 for _,c:=range []*EventCatalog{catalog,nil}{
  svc:=&OutboundService{Routes:routes,Sender:sender,EventCatalog:c}
  for _,channel:=range []string{"fangzhou","wanxin","new_platform",""}{
   routes.eventReportChannel=channel
   body:=[]byte(`{"event":"old_custom","ext":{"x":1}}`)
   req:=httptest.NewRequest(http.MethodPost,"/api/service/events/test",nil)
   ts,nonce:=strconv.FormatInt(time.Now().Unix(),10),"0011223344556677"
   req.Header.Set("x-app-id","110006")
   req.Header.Set("x-timestamp",ts)
   req.Header.Set("x-nonce",nonce)
   req.Header.Set("x-signature",signature.SignGameRequest([]byte("game-secret"),req.Method,req.URL.EscapedPath(),"110006",ts,nonce,body))
   if err:=svc.ReportEvent(req,"test","110006",body);!errors.Is(err,model.ErrUnsupportedGameEvent)||sender.calls!=0{t.Fatalf("unknown event forwarded: %s %v calls=%d",channel,err,sender.calls)}
  }
 }
}
