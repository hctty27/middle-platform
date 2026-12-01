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
	targets []model.ServerOpenTarget
	got [3]string
}

func (f *openRoutes) LookupServerOpen(_ context.Context, game, region, group string) (model.ServerOpenRoute, error) {
	f.got = [3]string{game, region, group}
	return model.ServerOpenRoute{Env:"test", GameSecret:"game-secret", Targets:f.targets}, nil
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

const serverOpenBody = `{"game_code":"game1","region_code":"region1","server_group_code":"group1","server_id":"1001","server_name":"一区","open_time":1793700000}`

func TestServerOpenSignedFanout(t *testing.T) {
	target := func(code, channel, key string) model.ServerOpenTarget {
		return model.ServerOpenTarget{AppCode:code,AppStatus:1,GlobalEnabled:1,ChannelEnabled:1,ConfigValid:true,EventReportChannel:channel,AppSecret:code+"-secret",WanxinAppKey:key}
	}
	disabled := target("disabled","wanxin","key")
	disabled.ChannelEnabled = 0
	routes := &openRoutes{targets:[]model.ServerOpenTarget{target("app-ok","wanxin","key-a"),target("app-fail","wanxin","key-b"),target("fangzhou","fangzhou",""),disabled,target("missing","wanxin","")}}
	sender := &openSender{calls:map[string]string{},secrets:map[string]string{}}
	outbound := &service.OutboundService{ServerOpenRoutes:routes,Sender:sender}
	handler := RouterWithPublishers(&fakeChecker{},fakeDB{},nil,nil,nil,outbound,nil)
	req := signedOpen(t,serverOpenBody)
	headers := req.Header.Clone()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec,req)
	var result struct { Code int; Data model.ServerOpenReport }
	if err := json.Unmarshal(rec.Body.Bytes(),&result); err != nil { t.Fatal(err) }
	if rec.Code != 502 || result.Code != 502 || result.Data.Total != 5 || result.Data.Success != 1 || result.Data.Failed != 2 || result.Data.Skipped != 2 {
		t.Fatalf("unexpected response: %d %s",rec.Code,rec.Body)
	}
	if routes.got != [3]string{"game1","region1","group1"} || len(sender.calls) != 2 { t.Fatalf("unexpected routing: %v / %v",routes.got,sender.calls) }
	for app,key := range map[string]string{"app-ok":"key-a","app-fail":"key-b"} {
		var event struct { Event string; Ext map[string]any }
		if err := json.Unmarshal([]byte(sender.calls[app]),&event); err != nil { t.Fatal(err) }
		if event.Event != "open_server_notice" || len(event.Ext) != 5 || event.Ext["server_id"] != "1001" || event.Ext["server_name"] != "一区" || event.Ext["event_time"] != "1793700000000" || event.Ext["timestamp"] != float64(1793700000) || event.Ext["ext_info"] != "{\"app_key\":\""+key+"\"}" || sender.secrets[app] != app+"-secret" {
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

func TestServerOpenRejectsInvalidBody(t *testing.T) {
	for _, body := range []string{
		strings.Replace(serverOpenBody,`"game_code":"game1"`,`"game_code":"game1","game_code":"other"`,1),
		strings.Replace(serverOpenBody,`"open_time":1793700000`,`"open_time":0`,1),
		strings.Replace(serverOpenBody,`"open_time":1793700000`,`"open_time":1,"env":"prod"`,1),
		strings.Replace(serverOpenBody,`"game_code":"game1",`,"",1),
		serverOpenBody+"{}",
	} {
		req := signedOpen(t,body)
		if _,_,err := parseServerOpenNotice(httptest.NewRecorder(),req); err == nil { t.Fatalf("accepted invalid body %s",body) }
	}
}
