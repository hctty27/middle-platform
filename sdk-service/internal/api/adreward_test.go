package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/adapter/adreward"
	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/sdk-service/internal/service"
	"hitall.com/middle-platform/shared/signature"
)

type rewardRoutes struct{ t *testing.T }

func (s rewardRoutes) LookupService(_ context.Context, app, env, code string) (model.Target, error) {
	if app != "100019" || env != "test" || code != "ad_reward" {
		s.t.Fatalf("route %s %s %s", app, env, code)
	}
	return model.Target{AppID: app, AppSecret: "platform-secret", GameSecret: "game-secret", AdapterName: "standard", AdRewardURL: "https://game.example.com/ad/reward"}, nil
}

type rewardClient func(*http.Request) (*http.Response, error)

func (c rewardClient) Do(r *http.Request) (*http.Response, error) { return c(r) }

func TestAdRewardForward(t *testing.T) {
	const ok = `{"code":0,"message":"ok","data":null}`
	for _, tc := range []struct {
		name, extra   string
		values        []string
		reply         string
		status, calls int
	}{
		{"required only", "", nil, ok, 200, 1},
		{"string ID and empty ext", `,"log_id":"watch_1","server_id":"1001","ext":""`, []string{"watch_1", "1001"}, ok, 200, 1},
		{"integer precision", `,"log_id":9007199254740993,"ext":" 透传 "`, []string{"9007199254740993", " 透传 "}, ok, 200, 1},
		{"zero", `,"log_id":0`, []string{"0"}, ok, 200, 1},
		{"unsigned field", `,"ext":"changed"`, nil, ok, 401, 0},
		{"duplicate", `,"open_id":"u"`, nil, ok, 400, 0},
		{"unknown", `,"unknown":""`, nil, ok, 400, 0},
		{"fraction", `,"log_id":1.2`, nil, ok, 400, 0},
		{"wrong type", `,"ext":{}`, nil, ok, 400, 0},
		{"game refused", "", nil, `{"code":1,"message":"no","data":null}`, 502, 1},
		{"missing data", "", nil, `{"code":0,"message":"ok"}`, 502, 1},
		{"timeout", "", nil, "", 504, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"open_id":"u","ad_unit_id":"a"` + tc.extra + `}`
			calls := 0
			client := rewardClient(func(r *http.Request) (*http.Response, error) {
				calls++
				raw, err := io.ReadAll(r.Body)
				if err != nil || string(raw) != body || r.Method != "POST" || r.URL.String() != "https://game.example.com/ad/reward" || !signature.VerifyGameHMAC(r, []byte("game-secret"), "100019", raw, time.Now()) {
					t.Fatalf("unexpected game request: %s %s %v", r.URL, raw, err)
				}
				if tc.reply == "" {
					return nil, context.DeadlineExceeded
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.reply))}, nil
			})
			registry, err := adreward.NewRegistry(map[string]adreward.Adapter{"standard": &adreward.Standard{Client: client}})
			if err != nil {
				t.Fatal(err)
			}
			h := RouterWithOptions(&fakeChecker{}, fakeDB{}, nil, nil, nil, nil, nil, RouterOptions{AdReward: &service.AdRewardService{Routes: rewardRoutes{t}, Adapters: registry}})
			r := httptest.NewRequest("POST", "/api/service/ad/reward/review", strings.NewReader(body))
			ts := strconv.FormatInt(time.Now().Unix(), 10)
			const nonce = "a1b2c3d4e5f60718"
			r.Header.Set("Content-Type", "application/json; charset=utf-8")
			r.Header.Set("x-app-id", "100019")
			r.Header.Set("x-timestamp", ts)
			r.Header.Set("x-nonce", nonce)
			r.Header.Set("x-signature", signature.SignValues(append([]string{"platform-secret", "100019", ts, nonce, "u", "a"}, tc.values...)...))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status || calls != tc.calls || (w.Code == 200 && strings.TrimSpace(w.Body.String()) != ok) {
				t.Fatalf("status=%d calls=%d body=%s", w.Code, calls, w.Body.String())
			}
		})
	}
}

func TestInvalidAdReward(t *testing.T) {
	for _, body := range []string{`{}`, `{"open_id":"u"}`, `{"ad_unit_id":"a"}`, `{"open_id":" ","ad_unit_id":"a"}`, `{"open_id":"u","ad_unit_id":"a"} {}`, `{"open_id":"u","ad_unit_id":"a","ext":"` + strings.Repeat("a", 8192) + `"}`} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if _, err := parseAdRewardBody(httptest.NewRecorder(), r); err == nil {
			t.Errorf("invalid input accepted (%d bytes)", len(body))
		}
	}
}
