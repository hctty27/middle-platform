package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-core/internal/model"
	"hitall.com/middle-platform/shared/signature"
)

const registrationTestAppID = "app1001"

type countingRegistrationConfigReader struct {
	calls int
	env   string
	app   model.ChannelApp
	group *model.BoundGroup
}

func (r *countingRegistrationConfigReader) Lookup(_ context.Context, _, env string) (model.ChannelApp, *model.BoundGroup, error) {
	r.calls++
	r.env = env
	return r.app, r.group, nil
}

type registrationOrderRepository struct {
	existing      *model.Order
	findCalls     int
	registerCalls int
	registered    model.Order
}

func (r *registrationOrderRepository) Find(_ context.Context, appID, gameOrderID string) (model.Order, error) {
	r.findCalls++
	if r.existing == nil || r.existing.AppID != appID || r.existing.GameOrderID != gameOrderID {
		return model.Order{}, model.ErrOrderNotFound
	}
	return *r.existing, nil
}

func (r *registrationOrderRepository) Register(_ context.Context, order model.Order) error {
	r.registerCalls++
	r.registered = order
	return nil
}

func (*registrationOrderRepository) ConfirmPayment(context.Context, int64, string, time.Time, int64, bool) error {
	return nil
}

func (*registrationOrderRepository) CompleteNotify(context.Context, int64, int, error) error {
	return nil
}

func (*registrationOrderRepository) ClaimDue(context.Context) (*model.Order, error) {
	return nil, nil
}

type registrationTestNotifier struct {
	validateCalls int
}

func (n *registrationTestNotifier) ValidateTarget(string) error {
	n.validateCalls++
	return nil
}

func (*registrationTestNotifier) Send(context.Context, model.Order, []byte) error {
	return nil
}

func prepareRegistrationTest(t *testing.T, existing *model.Order) (
	*OrderService,
	*countingRegistrationConfigReader,
	*registrationOrderRepository,
	*registrationTestNotifier,
	VerifiedRegistration,
	model.RegisterOrder,
) {
	t.Helper()

	configReader := &countingRegistrationConfigReader{
		app: model.ChannelApp{
			GameID:        42,
			Code:          registrationTestAppID,
			GameSDKConfig: []byte(`{"gameSecret":"game-secret"}`),
		},
		group: &model.BoundGroup{
			RegionSDKConfig: []byte(`{"payNotifyUrl":"https://game.example/pay"}`),
		},
	}
	orders := &registrationOrderRepository{existing: existing}
	notifier := &registrationTestNotifier{}
	svc := &OrderService{
		ConfigReader: configReader,
		Orders:       orders,
		Notifier:     notifier,
	}

	body := []byte(`{"game_order_id":"order-001","amount":600,"attach":"purchase"}`)
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := "0123456789abcdef"
	request := httptest.NewRequest(http.MethodPost, "/api/core/orders/prod/"+registrationTestAppID, nil)
	signed := signature.SignGameRequest([]byte("game-secret"), request.Method, request.URL.EscapedPath(), registrationTestAppID, timestamp, nonce, body)
	request.SetPathValue("env", "prod")
	request.SetPathValue("appid", registrationTestAppID)
	request.Header.Set("x-app-id", registrationTestAppID)
	request.Header.Set("x-timestamp", timestamp)
	request.Header.Set("x-nonce", nonce)
	request.Header.Set("x-signature", signed)

	verified, err := svc.VerifyRegistration(request, body, "prod", registrationTestAppID)
	if err != nil {
		t.Fatalf("订单验签失败: %v", err)
	}

	return svc, configReader, orders, notifier, verified, model.RegisterOrder{
		GameOrderID: "order-001",
		Amount:      600,
		Attach:      "purchase",
	}
}

func TestRegisterIdentityValidationAndIdempotency(t *testing.T) {
	id := func(n int64) *int64 { return &n }
	str := func(s string) *string { return &s }
	cases := []struct {
		name       string
		user, area *int64
		open       *string
		valid      bool
	}{
		{"absent", nil, nil, nil, true}, {"pair", id(1), id(2147483647), nil, true},
		{"empty open", id(1), id(2), str(""), false}, {"open without pair", nil, nil, str("x"), false},
		{"user only", id(1), nil, nil, false}, {"area only", nil, id(1), nil, false},
		{"zero", id(0), id(1), nil, false}, {"negative", id(1), id(-1), nil, false},
		{"overflow", id(2147483648), id(1), nil, false},
		{"space", id(1), id(1), str(" a"), false}, {"control", id(1), id(1), str("a\nb"), false},
		{"256 bytes", id(1), id(1), str(strings.Repeat("é", 128)), true},
		{"too long", id(1), id(1), str(strings.Repeat("é", 129)), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, orders, _, verified, req := prepareRegistrationTest(t, nil)
			req.UserID, req.AreaID, req.OpenID = tc.user, tc.area, tc.open
			err := svc.Register(context.Background(), "prod", registrationTestAppID, req, verified)
			if tc.valid {
				if err != nil || !orders.registered.SameIdentity(tc.user, tc.area, tc.open) {
					t.Fatalf("registration: %v", err)
				}
			} else if !errors.Is(err, ErrInvalidOrder) || orders.findCalls != 0 {
				t.Fatalf("invalid identity accepted: %v", err)
			}
		})
	}
	base := model.Order{AppID: registrationTestAppID, GameID: 42, Env: "prod", GameOrderID: "order-001", Amount: 600, Attach: "purchase", UserID: id(1), AreaID: id(2), OpenID: str("original")}
	for _, tc := range []struct {
		name       string
		user, area *int64
		open       *string
		match      bool
	}{
		{"equal", id(1), id(2), str("original"), true}, {"missing pair", nil, nil, nil, false},
		{"user changed", id(2), id(2), str("original"), false}, {"area changed", id(1), id(3), str("original"), false},
		{"open absent", id(1), id(2), nil, false}, {"open changed", id(1), id(2), str("x"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _, _, verified, req := prepareRegistrationTest(t, &base)
			req.UserID, req.AreaID, req.OpenID = tc.user, tc.area, tc.open
			err := svc.Register(context.Background(), "prod", registrationTestAppID, req, verified)
			if tc.match && err != nil || !tc.match && !errors.Is(err, model.ErrOrderConflict) {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}

func TestRegisterNewOrderReusesVerifiedConfig(t *testing.T) {
	svc, configReader, orders, notifier, verified, req := prepareRegistrationTest(t, nil)

	if err := svc.Register(context.Background(), "prod", registrationTestAppID, req, verified); err != nil {
		t.Fatalf("登记新订单失败: %v", err)
	}

	if configReader.calls != 1 {
		t.Fatalf("Store.Lookup 调用次数错误: got=%d want=1", configReader.calls)
	}
	if orders.findCalls != 1 || orders.registerCalls != 1 {
		t.Fatalf("订单仓储调用次数错误: Find=%d Register=%d", orders.findCalls, orders.registerCalls)
	}
	if notifier.validateCalls != 1 {
		t.Fatalf("通知地址校验次数错误: got=%d want=1", notifier.validateCalls)
	}
	if orders.registered.GameID != 42 || orders.registered.GameNotifyURL != "https://game.example/pay" {
		t.Fatalf("订单没有使用验签时的配置快照: %+v", orders.registered)
	}
}

func TestRegisterDuplicateOrderReusesVerifiedConfig(t *testing.T) {
	existing := &model.Order{
		ID:          7,
		AppID:       registrationTestAppID,
		GameID:      42,
		Env:         "prod",
		GameOrderID: "order-001",
		Amount:      600,
		Attach:      "purchase",
	}
	svc, configReader, orders, notifier, verified, req := prepareRegistrationTest(t, existing)

	if err := svc.Register(context.Background(), "prod", registrationTestAppID, req, verified); err != nil {
		t.Fatalf("重复订单幂等登记失败: %v", err)
	}

	if configReader.calls != 1 {
		t.Fatalf("Store.Lookup 调用次数错误: got=%d want=1", configReader.calls)
	}
	if orders.findCalls != 1 || orders.registerCalls != 0 {
		t.Fatalf("重复订单不应插入: Find=%d Register=%d", orders.findCalls, orders.registerCalls)
	}
	if notifier.validateCalls != 0 {
		t.Fatalf("重复订单不应重新读取或校验通知配置: got=%d", notifier.validateCalls)
	}
}

func TestReviewRegistrationUsesTestAndPreservesOriginalSignature(t *testing.T) {
	svc, reader, orders, _, _, req := prepareRegistrationTest(t, nil)
	body := []byte(`{"game_order_id":"order-001","amount":600,"attach":"purchase"}`)
	r := httptest.NewRequest(http.MethodPost, "/api/core/orders/review/"+registrationTestAppID, nil)
	r.SetPathValue("env", "review")
	r.SetPathValue("appid", registrationTestAppID)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := "0123456789abcdee"
	r.Header.Set("x-app-id", registrationTestAppID)
	r.Header.Set("x-timestamp", ts)
	r.Header.Set("x-nonce", nonce)
	r.Header.Set("x-signature", signature.SignGameRequest([]byte("game-secret"), r.Method, r.URL.EscapedPath(), registrationTestAppID, ts, nonce, body))
	verified, err := svc.VerifyRegistration(r, body, "review", registrationTestAppID)
	if err != nil || verified.Env != "test" || reader.env != "test" {
		t.Fatalf("review verify: %+v %v env=%q", verified, err, reader.env)
	}
	if err := svc.Register(context.Background(), "review", registrationTestAppID, req, verified); err != nil || orders.registered.Env != "test" {
		t.Fatalf("review register: %v env=%q", err, orders.registered.Env)
	}
	old := orders.registered
	old.Env = "review"
	orders.existing = &old
	if err := svc.Register(context.Background(), "test", registrationTestAppID, req, verified); err != nil || orders.registerCalls != 1 {
		t.Fatalf("historical review retry: %v registrations=%d", err, orders.registerCalls)
	}
	old.Env = "prod"
	if err := svc.Register(context.Background(), "test", registrationTestAppID, req, verified); !errors.Is(err, model.ErrOrderConflict) {
		t.Fatalf("production must remain isolated: %v", err)
	}
}
