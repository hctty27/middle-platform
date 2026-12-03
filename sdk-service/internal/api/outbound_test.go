package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/sdk-service/internal/platform"
	"hitall.com/middle-platform/sdk-service/internal/service"
	"hitall.com/middle-platform/shared/logging"
	"hitall.com/middle-platform/shared/signature"
)

type fakeOutbound struct {
	events        int
	subscriptions int
	raw           string
	appID         string
	env           string
}

func (f *fakeOutbound) ReportEvent(_ *http.Request, env, appID string, body []byte) error {
	f.events++
	f.env, f.appID, f.raw = env, appID, string(body)
	return nil
}
func (f *fakeOutbound) SendSubscribe(_ *http.Request, env, appID string, body []byte) error {
	f.subscriptions++
	f.env, f.appID, f.raw = env, appID, string(body)
	return nil
}

type leakingEventReporter struct{}

func (leakingEventReporter) ReportEvent(_ *http.Request, _, _ string, _ []byte) error {
	return errors.New("sensitive-upstream-error")
}

func TestEventInboundLoggingDoesNotExposePayloadOrErrors(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)
	handler := logging.HTTP(logging.Default(), RouterWithPublishers(&fakeChecker{}, fakeDB{}, nil, nil, nil, leakingEventReporter{}, nil))
	for _, payload := range []string{`{"event":"role_chat","event_time_ms":1,"ext":{"content":"sensitive-chat","open_id":"sensitive-user","ip":"192.0.2.1"}}`, `{"event":"role_chat","event_time_ms":1,"ext":{"content":"sensitive-chat"`} {
		req := httptest.NewRequest(http.MethodPost, "/api/service/events/test", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-app-id", "app1")
		handler.ServeHTTP(httptest.NewRecorder(), req)
	}
	for _, private := range []string{"sensitive-chat", "sensitive-user", "192.0.2.1", "sensitive-upstream-error", "request_body", "response_body"} {
		if strings.Contains(logs.String(), private) {
			t.Fatalf("inbound log contains %q: %s", private, logs.String())
		}
	}
}

func TestEventReportSyncOnly(t *testing.T) {
	for _, tc := range []struct {
		name   string
		modes  []string
		status int
		calls  int
	}{
		{"default", nil, 200, 1},
		{"legacy_sync", []string{"sync"}, 200, 1},
		{"removed_async", []string{"async"}, 400, 0},
		{"unknown", []string{"later"}, 400, 0},
		{"empty", []string{""}, 400, 0},
		{"repeated", []string{"sync", "async"}, 400, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outbound := &fakeOutbound{}
			handler := RouterWithPublishers(&fakeChecker{}, fakeDB{}, nil, nil, nil, outbound, nil)
			req := httptest.NewRequest(http.MethodPost, "/api/service/events/test", strings.NewReader(`{"event":"role_login","event_time_ms":1793700000123,"ext":{}}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("x-app-id", "110006")
			for _, mode := range tc.modes {
				req.Header.Add("X-Report-Mode", mode)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.status || outbound.events != tc.calls {
				t.Fatalf("status=%d calls=%d body=%s", rec.Code, outbound.events, rec.Body.String())
			}
		})
	}
}

type eventRoutes struct{}

func (eventRoutes) LookupService(_ context.Context, appID, env, _ string) (model.Target, error) {
	return model.Target{AppID: appID, Env: env, GameSecret: "game-secret", AppSecret: "platform-secret", EventReportChannel: "fangzhou"}, nil
}

func TestEventWaitsForPlatformResponse(t *testing.T) {
	const payload = `{"event":"role_login","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"role","original_server_id":"s1","original_server_name":"server"}}}`
	const want = `{"event":"login","ext":{"areaId":"s1","areaName":"server","loginTime":1793700000123,"offlineTime":0,"openId":"u1","roleId":"r1","roleName":"role","timestamp":1793700000}}`
	received := make(chan string, 1)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- string(body)
		<-release
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer upstream.Close()
	defer close(release)
	publisher, err := platform.NewPublisher(upstream.URL+"/report/event", "")
	if err != nil {
		t.Fatal(err)
	}
	outbound := &service.OutboundService{Routes: eventRoutes{}, Sender: publisher}
	handler := RouterWithPublishers(&fakeChecker{}, fakeDB{}, nil, nil, nil, outbound, nil)

	req := httptest.NewRequest(http.MethodPost, "/api/service/events/test", strings.NewReader(payload))
	const appID, nonce = "110006", "0011223344556677"
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-app-id", appID)
	req.Header.Set("x-timestamp", ts)
	req.Header.Set("x-nonce", nonce)
	req.Header.Set("x-signature", signature.SignGameRequest([]byte("game-secret"), req.Method, req.URL.EscapedPath(), appID, ts, nonce, []byte(payload)))

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		done <- rec
	}()
	select {
	case body := <-received:
		if body != want {
			t.Fatalf("平台收到的请求体: %s", body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("平台未收到同步上报")
	}
	select {
	case rec := <-done:
		t.Fatalf("平台响应前不应向游戏返回: status=%d body=%s", rec.Code, rec.Body.String())
	default:
	}
	// Release the upstream response; a failed platform request must reach the game.
	release <- struct{}{}
	select {
	case rec := <-done:
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("同步接口未等待并处理平台响应")
	}
}

func TestEventAndSubscribeRoutes(t *testing.T) {
	tests := []struct {
		name, path, body             string
		status, eventCalls, subCalls int
	}{
		{"事件正常", "/api/service/events/test", `{"event":"role_login","event_time_ms":1,"ext":{"roleId":"r1"}}`, 200, 1, 0},
		{"事件空对象", "/api/service/events/test", `{"event":"role_login","event_time_ms":1793700000123,"ext":{}}`, 200, 1, 0},
		{"事件缺失 ext", "/api/service/events/test", `{"event":"role_login","event_time_ms":1}`, 400, 0, 0},
		{"事件重复字段", "/api/service/events/test", `{"event":"a","event":"b","event_time_ms":1,"ext":{}}`, 400, 0, 0},
		{"事件非法字段", "/api/service/events/test", `{"event":"a","event_time_ms":1,"ext":{},"unexpected":1}`, 400, 0, 0},
		{"事件 ext 字符串", "/api/service/events/test", `{"event":"a","ext":"x"}`, 400, 0, 0},
		{"订阅只填必填", "/api/service/subscribe/test", `{"open_id":"u1","tpl_id":"tpl"}`, 200, 0, 1},
		{"订阅带微信模板", "/api/service/subscribe/test", `{"open_id":"u1","tpl_id":"tpl","data":"{\"thing1\":{\"value\":\"礼包\"}}"}`, 200, 0, 1},
		{"订阅缺模板", "/api/service/subscribe/test", `{"open_id":"u1"}`, 200, 0, 1},
		{"订阅旧格式", "/api/service/subscribe/test", ` {"templateId":"tpl","snOpenId":"u1","content":{"thing1":{"value":"礼包"}},"extend":{"gamePackageId":123}} `, 200, 0, 1},
		{"订阅 data 非字符串", "/api/service/subscribe/test", `{"open_id":"u1","tpl_id":"tpl","data":{"x":1}}`, 200, 0, 1},
		{"订阅 data 任意字符串", "/api/service/subscribe/test", `{"open_id":"u1","tpl_id":"tpl","data":"not-json"}`, 200, 0, 1},
		{"订阅重复字段", "/api/service/subscribe/test", `{"open_id":"u1","open_id":"u2","tpl_id":"tpl"}`, 200, 0, 1},
		{"订阅 ext 对象", "/api/service/subscribe/test", `{"open_id":"u1","tpl_id":"tpl","ext":{}}`, 200, 0, 1},
		{"订阅非法 JSON", "/api/service/subscribe/test", `{"broken":`, 400, 0, 0},
		{"订阅数组", "/api/service/subscribe/test", `[]`, 400, 0, 0},
		{"非法环境", "/api/service/subscribe/other", `{"open_id":"u1","tpl_id":"tpl"}`, 400, 0, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			outbound := &fakeOutbound{}
			handler := RouterWithPublishers(&fakeChecker{}, fakeDB{}, nil, nil, nil, outbound, outbound)
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("x-app-id", "110006")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.status || outbound.events != tc.eventCalls || outbound.subscriptions != tc.subCalls {
				t.Fatalf("HTTP %d, calls=%d/%d, response=%s", rec.Code, outbound.events, outbound.subscriptions, rec.Body.String())
			}
			if tc.status == 200 && (outbound.raw != tc.body ||
				!strings.Contains(rec.Body.String(), `"data":true`)) {
				t.Fatalf("请求 Body 或返回格式错误: %s", rec.Body.String())
			}
		})
	}
	oversized := &fakeOutbound{}
	oversizedHandler := RouterWithPublishers(&fakeChecker{}, fakeDB{}, nil, nil, nil, oversized, oversized)
	huge := `{"event":"role_login","event_time_ms":1,"ext":{"value":"` + strings.Repeat("x", 65536) + `"}}`
	request := httptest.NewRequest(http.MethodPost, "/api/service/events/test", strings.NewReader(huge))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-app-id", "110006")
	response := httptest.NewRecorder()
	oversizedHandler.ServeHTTP(response, request)
	if response.Code != http.StatusRequestEntityTooLarge || oversized.events != 0 {
		t.Fatalf("超长事件请求未拒绝: HTTP=%d calls=%d", response.Code, oversized.events)
	}
	request = httptest.NewRequest(http.MethodPost, "/api/service/subscribe/test", strings.NewReader(huge))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-app-id", "110006")
	response = httptest.NewRecorder()
	oversizedHandler.ServeHTTP(response, request)
	if response.Code != http.StatusRequestEntityTooLarge || oversized.subscriptions != 0 {
		t.Fatalf("超长订阅请求未拒绝: HTTP=%d calls=%d", response.Code, oversized.subscriptions)
	}
	legacy := RouterWithServices(&fakeChecker{}, fakeDB{}, nil, nil)
	for _, path := range []string{"/api/service/events/test", "/api/service/subscribe/test"} {
		rec := httptest.NewRecorder()
		legacy.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("缺少业务依赖时不应注册路由: %s", path)
		}
	}
}

func TestOutboundAuthFailureLogsSafeReasonAndRefinesMessage(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
	defer slog.SetDefault(previous)

	outbound := &service.OutboundService{Routes: eventRoutes{}}
	handler := logging.HTTP(logging.Default(), RouterWithPublishers(&fakeChecker{}, fakeDB{}, nil, nil, nil, outbound, outbound))
	payload := `{"event":"role_login","event_time_ms":1,"ext":{"content":"sensitive-chat-do-not-log"}}`

	send := func(ts, signSecret string) (int, map[string]any) {
		logs.Reset()
		req := httptest.NewRequest(http.MethodPost, "/api/service/events/test", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-app-id", "110006")
		req.Header.Set("x-timestamp", ts)
		req.Header.Set("x-nonce", "0011223344556677")
		req.Header.Set("x-signature", signature.SignGameRequest([]byte(signSecret), req.Method, req.URL.EscapedPath(), "110006", ts, "0011223344556677", []byte(payload)))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response %s: %v", rec.Body.String(), err)
		}
		return rec.Code, resp
	}

	skewTs := strconv.FormatInt(time.Now().Add(10*time.Minute).Unix(), 10)
	code, resp := send(skewTs, "game-secret")
	if code != 401 || resp["message"] != "游戏请求时间戳偏差超过允许范围" {
		t.Fatalf("skew resp: code=%d resp=%v", code, resp)
	}
	if !strings.Contains(logs.String(), `"failure":"signature_invalid"`) ||
		!strings.Contains(logs.String(), `"reason":"timestamp_skew"`) ||
		!strings.Contains(logs.String(), `"skew_seconds":`) {
		t.Fatalf("expected structured skew log, got %s", logs.String())
	}
	if strings.Contains(logs.String(), "sensitive-chat-do-not-log") || strings.Contains(logs.String(), "game-secret") {
		t.Fatalf("sensitive payload/secret leaked in log: %s", logs.String())
	}

	nowTs := strconv.FormatInt(time.Now().Unix(), 10)
	code, resp = send(nowTs, "wrong-secret")
	if code != 401 || resp["message"] != "游戏请求签名不匹配" {
		t.Fatalf("mismatch resp: code=%d resp=%v", code, resp)
	}
	if !strings.Contains(logs.String(), `"failure":"signature_invalid"`) ||
		!strings.Contains(logs.String(), `"reason":"signature_mismatch"`) {
		t.Fatalf("expected structured mismatch log, got %s", logs.String())
	}
}
