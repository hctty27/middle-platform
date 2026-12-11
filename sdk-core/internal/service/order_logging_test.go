package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-core/internal/model"
	"hitall.com/middle-platform/sdk-core/internal/payment"
	"hitall.com/middle-platform/shared/signature"
)

type businessLogConfigReader struct {
	app   model.ChannelApp
	group *model.BoundGroup
	err   error
}

func (r *businessLogConfigReader) Lookup(context.Context, string, string) (model.ChannelApp, *model.BoundGroup, error) {
	return r.app, r.group, r.err
}

type businessLogOrderStore struct {
	found      model.Order
	findErr    error
	registerErr error
	notifyErr  error
}

func (s *businessLogOrderStore) Find(context.Context, string, string) (model.Order, error) {
	return s.found, s.findErr
}
func (s *businessLogOrderStore) Register(context.Context, model.Order) error {
	return s.registerErr
}
func (s *businessLogOrderStore) ConfirmPayment(context.Context, int64, string, time.Time, int64, bool) error {
	return nil
}
func (s *businessLogOrderStore) CompleteNotify(context.Context, int64, int, error) error {
	return s.notifyErr
}
func (s *businessLogOrderStore) ClaimDue(context.Context) (*model.Order, error) {
	return nil, nil
}

type businessLogNotifier struct{}

func (businessLogNotifier) ValidateTarget(string) error { return nil }
func (businessLogNotifier) Send(context.Context, model.Order, []byte) error { return nil }

type businessLogSecretReader struct{}

func (businessLogSecretReader) LookupPlatformPaymentConfig(context.Context, string) (model.PlatformPaymentConfig, error) {
	return model.PlatformPaymentConfig{Secret: "test-secret-not-for-logs", AmountCheck: true}, nil
}

func captureOrderBusinessLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	out := new(bytes.Buffer)
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(out, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return out
}

func orderLogRecord(t *testing.T, out *bytes.Buffer) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) == 0 || lines[0] == "" {
		t.Fatal("expected a business log")
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &record); err != nil {
		t.Fatalf("decode log: %v: %s", err, out.String())
	}
	return record
}

func TestPaymentOrderRegistrationBusinessLogs(t *testing.T) {
	out := captureOrderBusinessLogs(t)
	store := &businessLogOrderStore{findErr: model.ErrOrderNotFound}
	svc := &OrderService{Orders: store, Notifier: businessLogNotifier{}}
	req := model.RegisterOrder{GameOrderID: "game-123", Amount: 600, Attach: "private-attach-do-not-log"}
	verified := VerifiedRegistration{
		AppID: "12345", Env: "prod",
		App: model.ChannelApp{Code: "12345", GameID: 42},
		Group: model.BoundGroup{RegionSDKConfig: json.RawMessage(`{"payNotifyUrl":"https://example.com/game/notify"}`)},
	}
	if err := svc.Register(context.Background(), "prod", "12345", req, verified); err != nil {
		t.Fatal(err)
	}
	record := orderLogRecord(t, out)
	if record["msg"] != "订单登记已处理" || record["app_id"] != "12345" || record["game_order_id"] != "game-123" {
		t.Fatalf("registration log: %v", record)
	}
	if strings.Contains(out.String(), req.Attach) {
		t.Fatalf("sensitive attach was logged: %s", out.String())
	}

	out.Reset()
	store.findErr = nil
	store.found = model.Order{GameID: 42, Env: "prod", Amount: req.Amount, Attach: req.Attach}
	if err := svc.Register(context.Background(), "prod", "12345", req, verified); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Fatalf("idempotent registration should not emit INFO: %s", out.String())
	}

	out.Reset()
	store.findErr = model.ErrOrderNotFound
	store.registerErr = model.ErrOrderConflict
	if err := svc.Register(context.Background(), "prod", "12345", req, verified); !errors.Is(err, model.ErrOrderConflict) {
		t.Fatalf("registration conflict: %v", err)
	}
	record = orderLogRecord(t, out)
	if record["level"] != "WARN" || record["failure"] != "order_conflict" || record["stage"] != "persist_order" {
		t.Fatalf("registration failure log: %v", record)
	}
	if strings.Contains(out.String(), req.Attach) {
		t.Fatalf("sensitive attach was logged: %s", out.String())
	}
}

func TestPaymentCallbackFailureLogSafe(t *testing.T) {
	out := captureOrderBusinessLogs(t)
	store := &businessLogOrderStore{
		found: model.Order{ID: 77, AppID: "12345", GameOrderID: "game-123", Amount: 600},
	}
	svc := &OrderService{Orders: store, PlatformSecretReader: businessLogSecretReader{}}
	callback := model.PaymentCallback{
		OrderNo: "platform-987", GameOrderID: "game-123",
		Amount: 600, Attach: "sensitive-callback-attach", PaidAt: "2026-11-19T08:00:00Z",
	}
	if _, err := svc.Receive(context.Background(), "12345", http.Header{}, callback); err == nil {
		t.Fatal("expected signature verification to fail")
	}
	record := orderLogRecord(t, out)
	if record["msg"] != "支付回调处理失败" || record["stage"] != "verify_signature" || record["failure"] != "signature_invalid" ||
		record["reason"] != string(signature.GameHMACInvalidHeader) ||
		record["order_id"] != float64(77) || record["platform_order_no"] != "platform-987" {
		t.Fatalf("callback failure log: %v", record)
	}
	if strings.Contains(out.String(), callback.Attach) || strings.Contains(out.String(), "test-secret-not-for-logs") {
		t.Fatalf("sensitive payment material was logged: %s", out.String())
	}
}

func TestVerifyRegistrationFailureLogs(t *testing.T) {
	out := captureOrderBusinessLogs(t)
	body := []byte(`{"game_order_id":"game-123","amount":600,"attach":"private-attach"}`)
	secret := "test-secret-do-not-log"
	config := &businessLogConfigReader{
		app:   model.ChannelApp{Code: "12345", GameID: 42, GameSDKConfig: json.RawMessage(`{"gameSecret":"` + secret + `"}`)},
		group: &model.BoundGroup{RegionSDKConfig: json.RawMessage(`{"payNotifyUrl":"https://example.com/notify"}`)},
	}
	svc := &OrderService{ConfigReader: config}

	makeReq := func(ts string, signSecret string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/api/core/orders/test/12345", nil)
		req.SetPathValue("env", "test")
		req.SetPathValue("appid", "12345")
		nonce := "0123456789abcdef"
		req.Header.Set("x-app-id", "12345")
		req.Header.Set("x-timestamp", ts)
		req.Header.Set("x-nonce", nonce)
		req.Header.Set("x-signature", signature.SignGameRequest([]byte(signSecret), http.MethodPost, req.URL.EscapedPath(), "12345", ts, nonce, body))
		return req
	}

	// 1. Timestamp skew
	skewedTs := strconv.FormatInt(time.Now().Add(10*time.Minute).Unix(), 10)
	if _, err := svc.VerifyRegistration(makeReq(skewedTs, secret), body, "test", "12345"); err == nil {
		t.Fatal("expected timestamp skew failure")
	}
	record := orderLogRecord(t, out)
	if record["msg"] != "订单登记鉴权失败" || record["stage"] != "verify_signature" ||
		record["failure"] != "signature_invalid" || record["reason"] != string(signature.GameHMACTimestampSkew) {
		t.Fatalf("skew log: %v", record)
	}
	if _, hasSkew := record["skew_seconds"]; !hasSkew {
		t.Fatalf("expected skew_seconds in log: %v", record)
	}
	if strings.Contains(out.String(), secret) || strings.Contains(out.String(), "private-attach") {
		t.Fatalf("sensitive data leaked: %s", out.String())
	}

	// 2. Signature mismatch
	out.Reset()
	nowTs := strconv.FormatInt(time.Now().Unix(), 10)
	if _, err := svc.VerifyRegistration(makeReq(nowTs, "wrong-secret"), body, "test", "12345"); err == nil {
		t.Fatal("expected signature mismatch")
	}
	record = orderLogRecord(t, out)
	if record["failure"] != "signature_invalid" || record["reason"] != string(signature.GameHMACSignatureMismatch) {
		t.Fatalf("mismatch log: %v", record)
	}

	// 3. Missing game secret
	out.Reset()
	config.app.GameSDKConfig = json.RawMessage(`{}`)
	if _, err := svc.VerifyRegistration(makeReq(nowTs, secret), body, "test", "12345"); err == nil {
		t.Fatal("expected missing secret failure")
	}
	record = orderLogRecord(t, out)
	if record["level"] != "ERROR" || record["stage"] != "parse_game_secret" ||
		record["failure"] != "invalid_config" || record["reason"] != "missing_game_secret" {
		t.Fatalf("missing secret log: %v", record)
	}
}

func TestPaymentNotifyBusinessLogs(t *testing.T) {
	out := captureOrderBusinessLogs(t)
	store := &businessLogOrderStore{}
	svc := &OrderService{Orders: store}
	order := model.Order{
		ID: 77, AppID: "12345", GameOrderID: "game-123", PlatformOrderNo: "platform-987",
		NotifyAttempts: 2, Attach: "private-order-attach",
	}
	if err := svc.completeNotify(order, nil); err != nil {
		t.Fatal(err)
	}
	record := orderLogRecord(t, out)
	if record["msg"] != "游戏发货通知完成" || record["attempt"] != float64(2) {
		t.Fatalf("notify success log: %v", record)
	}
	out.Reset()
	remoteErr := errors.New("sensitive-remote-response")
	if err := svc.completeNotify(order, remoteErr); !errors.Is(err, remoteErr) {
		t.Fatalf("notify failure: %v", err)
	}
	record = orderLogRecord(t, out)
	if record["level"] != "WARN" || record["failure"] != "notify_failed" {
		t.Fatalf("notify failure log: %v", record)
	}
	if strings.Contains(out.String(), "sensitive-remote-response") || strings.Contains(out.String(), order.Attach) {
		t.Fatalf("sensitive notification content was logged: %s", out.String())
	}
	out.Reset()
	if err := svc.completeNotify(order, model.ErrNotifyDeferred); !errors.Is(err, model.ErrNotifyDeferred) {
		t.Fatalf("deferred notify: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("local gate deferral should not emit an INFO/WARN log: %s", out.String())
	}
	out.Reset()
	store.notifyErr = model.ErrNotifyResultNotApplied
	if err := svc.completeNotify(order, nil); !errors.Is(err, model.ErrNotifyResultNotApplied) {
		t.Fatalf("expected stale completion error, got %v", err)
	}
	record = orderLogRecord(t, out)
	if record["level"] != "WARN" || record["msg"] != "发货通知结果未写入" || record["failure"] != "stale_or_completed" {
		t.Fatalf("stale completion log: %v", record)
	}
	out.Reset()
	store.notifyErr = errors.New("sensitive-database-error")
	if err := svc.completeNotify(order, nil); err == nil {
		t.Fatal("expected persistence error")
	}
	record = orderLogRecord(t, out)
	if record["level"] != "ERROR" || record["failure"] != "persist_failed" {
		t.Fatalf("persist failure log: %v", record)
	}
	if strings.Contains(out.String(), "sensitive-database-error") {
		t.Fatalf("sensitive persistence error was logged: %s", out.String())
	}
}

func TestOrderLogFailureLevels(t *testing.T) {
	for _, tc := range []struct {
		err   error
		level slog.Level
	}{
		{ErrInvalidOrder, slog.LevelInfo},
		{model.ErrOrderNotFound, slog.LevelInfo},
		{model.ErrOrderConflict, slog.LevelWarn},
		{payment.ErrSignature, slog.LevelWarn},
		{model.ErrInvalidConfig, slog.LevelError},
		{errors.New("database unavailable"), slog.LevelError},
	} {
		if got := orderLogLevel(tc.err); got != tc.level {
			t.Fatalf("error %v: expected %s, got %s", tc.err, tc.level, got)
		}
	}
}

func TestOrderRegistrationDatabaseFailureIsError(t *testing.T) {
	out := captureOrderBusinessLogs(t)
	store := &businessLogOrderStore{findErr: errors.New("private-db-error")}
	svc := &OrderService{Orders: store}
	req := model.RegisterOrder{GameOrderID: "game-123", Amount: 600}
	verified := VerifiedRegistration{
		AppID: "12345", Env: "prod",
		App: model.ChannelApp{Code: "12345", GameID: 42},
	}
	if err := svc.Register(context.Background(), "prod", "12345", req, verified); err == nil {
		t.Fatal("database lookup must fail")
	}
	record := orderLogRecord(t, out)
	if record["level"] != "ERROR" || record["failure"] != "internal_error" {
		t.Fatalf("expected ERROR for database failure: %v", record)
	}
	if strings.Contains(out.String(), "private-db-error") {
		t.Fatalf("database diagnostic should not leak: %s", out.String())
	}
}
