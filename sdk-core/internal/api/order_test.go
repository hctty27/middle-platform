package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-core/internal/model"
	"hitall.com/middle-platform/sdk-core/internal/service"
	"hitall.com/middle-platform/shared/signature"
)

func TestDecodeOptionalIdentity(t *testing.T) {
	required := []string{"game_order_id", "amount", "attach"}
	optional := []string{"role_id", "original_server_id", "current_server_id", "open_id", "product_id", "product_name", "user_id", "area_id"}
	cases := []struct {
		suffix string
		valid  bool
	}{
		{"", true},
		{`,"role_id":"r1","original_server_id":"s1","open_id":"u1"`, true},
		{`,"role_id":"r1","original_server_id":"s1","current_server_id":"s2","open_id":"u1"`, true},
		{`,"product_id":"pkg_128","product_name":"月卡 30元"`, true},
		{`,"product_id":"pkg_128"`, true},
		{`,"product_name":"月卡礼包"`, true},
		{`,"product_id":null`, false},
		{`,"product_name":null`, false},
		{`,"product_id":128`, false},
		{`,"product_id":"pkg_1","product_id":"pkg_2"`, false},
		{`,"role_id":null`, false},
		{`,"original_server_id":1`, false},
		{`,"current_server_id":2`, false},
		{`,"user_id":1,"area_id":2147483647`, true},
		{`,"user_id":1,"area_id":2,"open_id":""`, true},
		{`,"user_id":null`, false}, {`,"open_id":null`, false},
		{`,"user_id":"1"`, false}, {`,"area_id":1.0`, false},
		{`,"open_id":3`, false}, {`,"user_id":1,"user_id":2`, false},
		{`,"User_ID":1`, false}, {`,"unknown":1`, false},
	}
	for _, tc := range cases {
		raw := `{"game_order_id":"1","amount":2,"attach":""` + tc.suffix + `}`
		var req model.RegisterOrder
		err := decodeOrderJSON([]byte(raw), required, &req, optional...)
		if (err == nil) != tc.valid {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

func TestDecodeStrict(t *testing.T) {
	cases := []string{
		`{"game_order_id":"1","amount":2,"amount":3,"attach":""}`,
		`{"game_order_id":"1","amount":2}`,
		`{"game_order_id":"1","amount":2,"attach":"","extra":1}`,
		`{"game_order_id":"1","amount":"2","attach":""}`,
	}
	for _, raw := range cases {
		var req model.RegisterOrder
		if err := decodeOrderJSON([]byte(raw), []string{"game_order_id", "amount", "attach"}, &req); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

type orderAPIConfigReader struct {
	app   model.ChannelApp
	group *model.BoundGroup
}

func (r *orderAPIConfigReader) Lookup(context.Context, string, string) (model.ChannelApp, *model.BoundGroup, error) {
	return r.app, r.group, nil
}

type orderAPIStore struct{}

func (orderAPIStore) Find(context.Context, string, string) (model.Order, error) {
	return model.Order{}, model.ErrOrderNotFound
}
func (orderAPIStore) Register(context.Context, model.Order) error { return nil }
func (orderAPIStore) ConfirmPayment(context.Context, int64, string, time.Time, int64, bool) error {
	return nil
}
func (orderAPIStore) CompleteNotify(context.Context, int64, int, error) error { return nil }
func (orderAPIStore) ClaimDue(context.Context) (*model.Order, error)          { return nil, nil }

type orderAPINotifier struct{}

func (orderAPINotifier) ValidateTarget(string) error               { return nil }
func (orderAPINotifier) Send(context.Context, model.Order, []byte) error { return nil }

func TestOrderErrorMessagesRefinedWithoutChangingSchema(t *testing.T) {
	secret := "game-secret-123"
	cfg := &orderAPIConfigReader{
		app:   model.ChannelApp{Code: "110006", GameID: 1, GameSDKConfig: json.RawMessage(`{"gameSecret":"` + secret + `"}`)},
		group: &model.BoundGroup{RegionSDKConfig: json.RawMessage(`{"payNotifyUrl":"https://example.com/notify"}`)},
	}
	svc := &service.OrderService{
		ConfigReader: cfg,
		Orders:       orderAPIStore{},
		Notifier:     orderAPINotifier{},
	}
	handler := Router(&fakeFetcher{}, fakePinger{}, svc)

	postOrder := func(ts, nonce, signSecret, body string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, "/api/core/orders/test/110006", strings.NewReader(body))
		req.Header.Set("x-app-id", "110006")
		req.Header.Set("x-timestamp", ts)
		req.Header.Set("x-nonce", nonce)
		req.Header.Set("x-signature", signature.SignGameRequest([]byte(signSecret), http.MethodPost, req.URL.EscapedPath(), "110006", ts, nonce, []byte(body)))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response %s: %v", rec.Body.String(), err)
		}
		if _, hasReason := resp["reason"]; hasReason {
			t.Fatalf("response schema must not expose reason field: %s", rec.Body.String())
		}
		return rec.Code, resp
	}

	validBody := `{"game_order_id":"G100","amount":600,"attach":"{}"}`
	nowTs := strconv.FormatInt(time.Now().Unix(), 10)
	skewTs := strconv.FormatInt(time.Now().Add(10*time.Minute).Unix(), 10)

	// 401 cases
	code, resp := postOrder(skewTs, "0123456789abcdef", secret, validBody)
	if code != 401 || resp["message"] != "请求时间戳偏差超过允许范围" {
		t.Fatalf("timestamp skew response: code=%d resp=%v", code, resp)
	}
	code, resp = postOrder(nowTs, "0123456789abcdef", "wrong-secret", validBody)
	if code != 401 || resp["message"] != "请求签名不匹配" {
		t.Fatalf("mismatch response: code=%d resp=%v", code, resp)
	}
	code, resp = postOrder(nowTs, "bad-nonce", secret, validBody)
	if code != 401 || resp["message"] != "请求签名头缺失或格式不合法" {
		t.Fatalf("invalid header response: code=%d resp=%v", code, resp)
	}

	// 400 cases
	code, resp = postOrder(nowTs, "0123456789abcdef", secret, `{"game_order_id":"G100","amount":600}`)
	if code != 400 || resp["message"] != "缺少必填字段: attach" {
		t.Fatalf("missing field response: code=%d resp=%v", code, resp)
	}
	code, resp = postOrder(nowTs, "0123456789abcdef", secret, `{"game_order_id":"G100","amount":600,"attach":null}`)
	if code != 400 || resp["message"] != "请求字段 attach 不能为 null" {
		t.Fatalf("null field response: code=%d resp=%v", code, resp)
	}

	// 422 cases
	cfg.group.RegionSDKConfig = json.RawMessage(`{}`)
	code, resp = postOrder(nowTs, "0123456789abcdef", secret, validBody)
	if code != 422 || resp["message"] != "大区支付回调地址未配置" {
		t.Fatalf("missing payNotifyUrl response: code=%d resp=%v", code, resp)
	}
	cfg.app.GameSDKConfig = json.RawMessage(`{}`)
	code, resp = postOrder(nowTs, "0123456789abcdef", secret, validBody)
	if code != 422 || resp["message"] != "游戏签名密钥未配置或为空" {
		t.Fatalf("missing gameSecret response: code=%d resp=%v", code, resp)
	}
}
