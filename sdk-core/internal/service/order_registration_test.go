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
		name                             string
		role, origSrv, currSrv, open     *string
		user, area                       *int64
		wantRole, wantOrig, wantCurr     *string
		valid                            bool
	}{
		{"absent", nil, nil, nil, nil, nil, nil, nil, nil, nil, true},
		{"canonical without current", str("r1"), str("s1"), nil, str("u1"), nil, nil, str("r1"), str("s1"), nil, true},
		{"canonical with current", str("r1"), str("s1"), str("s2"), str("u1"), nil, nil, str("r1"), str("s1"), str("s2"), true},
		{"canonical 128 bytes", str(strings.Repeat("é", 64)), str(strings.Repeat("a", 128)), str(strings.Repeat("b", 128)), str(strings.Repeat("é", 128)), nil, nil, str(strings.Repeat("é", 64)), str(strings.Repeat("a", 128)), str(strings.Repeat("b", 128)), true},
		{"canonical role too long", str(strings.Repeat("a", 129)), str("s1"), nil, str("u1"), nil, nil, nil, nil, nil, false},
		{"canonical orig too long", str("r1"), str(strings.Repeat("a", 129)), nil, str("u1"), nil, nil, nil, nil, nil, false},
		{"canonical current too long", str("r1"), str("s1"), str(strings.Repeat("a", 129)), str("u1"), nil, nil, nil, nil, nil, false},
		{"canonical missing open", str("r1"), str("s1"), nil, nil, nil, nil, nil, nil, nil, false},
		{"canonical missing orig", str("r1"), nil, nil, str("u1"), nil, nil, nil, nil, nil, false},
		{"canonical missing role", nil, str("s1"), nil, str("u1"), nil, nil, nil, nil, nil, false},
		{"canonical current only", nil, nil, str("s2"), nil, nil, nil, nil, nil, nil, false},
		{"canonical space", str(" r1"), str("s1"), nil, str("u1"), nil, nil, nil, nil, nil, false},
		{"canonical control", str("r1"), str("s1\n"), nil, str("u1"), nil, nil, nil, nil, nil, false},
		{"canonical empty current", str("r1"), str("s1"), str(""), str("u1"), nil, nil, nil, nil, nil, false},
		{"mixed canonical and legacy", str("r1"), str("s1"), nil, str("u1"), id(1), id(2), nil, nil, nil, false},
		{"mixed current and legacy", nil, nil, str("s2"), str("u1"), id(1), id(2), nil, nil, nil, false},
		{"legacy pair", nil, nil, nil, nil, id(1), id(2147483647), str("1"), nil, str("2147483647"), true},
		{"legacy with open", nil, nil, nil, str("u1"), id(1), id(2), str("1"), nil, str("2"), true},
		{"empty open", nil, nil, nil, str(""), id(1), id(2), nil, nil, nil, false},
		{"open without pair", nil, nil, nil, str("x"), nil, nil, nil, nil, nil, false},
		{"user only", nil, nil, nil, nil, id(1), nil, nil, nil, nil, false},
		{"area only", nil, nil, nil, nil, nil, id(1), nil, nil, nil, false},
		{"zero", nil, nil, nil, nil, id(0), id(1), nil, nil, nil, false},
		{"negative", nil, nil, nil, nil, id(1), id(-1), nil, nil, nil, false},
		{"overflow", nil, nil, nil, nil, id(2147483648), id(1), nil, nil, nil, false},
		{"space", nil, nil, nil, str(" a"), id(1), id(1), nil, nil, nil, false},
		{"control", nil, nil, nil, str("a\nb"), id(1), id(1), nil, nil, nil, false},
		{"256 bytes", nil, nil, nil, str(strings.Repeat("é", 128)), id(1), id(1), str("1"), nil, str("1"), true},
		{"too long", nil, nil, nil, str(strings.Repeat("é", 129)), id(1), id(1), nil, nil, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, orders, _, verified, req := prepareRegistrationTest(t, nil)
			req.RoleID, req.OriginalServerID, req.CurrentServerID = tc.role, tc.origSrv, tc.currSrv
			req.UserID, req.AreaID, req.OpenID = tc.user, tc.area, tc.open
			err := svc.Register(context.Background(), "prod", registrationTestAppID, req, verified)
			if tc.valid {
				if err != nil || !orders.registered.SameIdentity(tc.wantRole, tc.wantOrig, tc.wantCurr, tc.open) {
					t.Fatalf("registration: %v got=%+v", err, orders.registered)
				}
			} else if !errors.Is(err, ErrInvalidOrder) || orders.findCalls != 0 {
				t.Fatalf("invalid identity accepted: %v", err)
			}
		})
	}
	base := model.Order{
		AppID: registrationTestAppID, GameID: 42, Env: "prod", GameOrderID: "order-001", Amount: 600, Attach: "purchase",
		RoleID: str("1"), OriginalServerID: nil, CurrentServerID: str("2"), OpenID: str("original"),
	}
	for _, tc := range []struct {
		name                         string
		role, origSrv, currSrv, open *string
		user, area                   *int64
		match                        bool
	}{
		{"legacy equal", nil, nil, nil, str("original"), id(1), id(2), true},
		{"missing pair", nil, nil, nil, nil, nil, nil, false},
		{"user changed", nil, nil, nil, str("original"), id(2), id(2), false},
		{"area changed", nil, nil, nil, str("original"), id(1), id(3), false},
		{"open absent", nil, nil, nil, nil, id(1), id(2), false},
		{"open changed", nil, nil, nil, str("x"), id(1), id(2), false},
		{"canonical differs by orig server", str("1"), str("s1"), str("2"), str("original"), nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _, _, verified, req := prepareRegistrationTest(t, &base)
			req.RoleID, req.OriginalServerID, req.CurrentServerID = tc.role, tc.origSrv, tc.currSrv
			req.UserID, req.AreaID, req.OpenID = tc.user, tc.area, tc.open
			err := svc.Register(context.Background(), "prod", registrationTestAppID, req, verified)
			if tc.match && err != nil || !tc.match && !errors.Is(err, model.ErrOrderConflict) {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
	canonicalBase := model.Order{
		AppID: registrationTestAppID, GameID: 42, Env: "prod", GameOrderID: "order-001", Amount: 600, Attach: "purchase",
		RoleID: str("r1"), OriginalServerID: str("s1"), CurrentServerID: str("s2"), OpenID: str("u1"),
	}
	for _, tc := range []struct {
		name                         string
		role, origSrv, currSrv, open *string
		match                        bool
	}{
		{"canonical equal", str("r1"), str("s1"), str("s2"), str("u1"), true},
		{"canonical current changed", str("r1"), str("s1"), str("s3"), str("u1"), false},
		{"canonical current omitted", str("r1"), str("s1"), nil, str("u1"), false},
		{"canonical orig changed", str("r1"), str("s9"), str("s2"), str("u1"), false},
		{"canonical role changed", str("r2"), str("s1"), str("s2"), str("u1"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _, _, verified, req := prepareRegistrationTest(t, &canonicalBase)
			req.RoleID, req.OriginalServerID, req.CurrentServerID, req.OpenID = tc.role, tc.origSrv, tc.currSrv, tc.open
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

func TestRegisterProductValidationAndConflict(t *testing.T) {
	str := func(s string) *string { return &s }
	equalOpt := func(a, b *string) bool {
		return a == nil && b == nil || a != nil && b != nil && *a == *b
	}
	tooLongID := strings.Repeat("p", 129)
	truncID := strings.Repeat("p", 128)
	tooLongName := strings.Repeat("礼", 260)
	truncName := strings.Repeat("礼", 256)
	for _, tc := range []struct {
		name               string
		id, prod           *string
		wantID, wantProd   *string
	}{
		{"both omitted", nil, nil, nil, nil},
		{"both valid", str("pkg_30"), str("月卡 30元"), str("pkg_30"), str("月卡 30元")},
		{"id only", str("pkg_30"), nil, str("pkg_30"), nil},
		{"name only", nil, str("月卡礼包"), nil, str("月卡礼包")},
		{"empty id becomes nil", str(""), str("月卡礼包"), nil, str("月卡礼包")},
		{"trim space name", str("pkg_30"), str("  \u3000月卡\t "), str("pkg_30"), str("月卡")},
		{"control char cleaned", str("pkg\n30\x07"), str("超值\r\n礼包"), str("pkg 30"), str("超值  礼包")},
		{"blank name becomes nil", str("pkg_30"), str(" \r\n\t "), str("pkg_30"), nil},
		{"too long id truncated", &tooLongID, nil, &truncID, nil},
		{"too long name truncated by rune", nil, &tooLongName, nil, &truncName},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, orders, _, verified, req := prepareRegistrationTest(t, nil)
			req.ProductID, req.ProductName = tc.id, tc.prod
			if err := svc.Register(context.Background(), "prod", registrationTestAppID, req, verified); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !equalOpt(orders.registered.ProductID, tc.wantID) || !equalOpt(orders.registered.ProductName, tc.wantProd) {
				t.Fatalf("product mismatch: got=(%v,%v) want=(%v,%v)",
					orders.registered.ProductID, orders.registered.ProductName, tc.wantID, tc.wantProd)
			}
		})
	}
	existing := model.Order{
		AppID: registrationTestAppID, GameID: 42, Env: "prod", GameOrderID: "order-001", Amount: 600, Attach: "purchase",
		ProductID: str("pkg_30"), ProductName: str("月卡礼包"),
	}
	for _, tc := range []struct {
		name     string
		id, prod *string
		match    bool
	}{
		{"same product", str("pkg_30"), str("月卡礼包"), true},
		{"same product after normalize", str(" pkg_30 "), str("月卡礼包\n"), true},
		{"changed id", str("pkg_68"), str("月卡礼包"), false},
		{"changed name", str("pkg_30"), str("超值月卡"), false},
		{"omitted product", nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _, _, verified, req := prepareRegistrationTest(t, &existing)
			req.ProductID, req.ProductName = tc.id, tc.prod
			err := svc.Register(context.Background(), "prod", registrationTestAppID, req, verified)
			if tc.match && err != nil || !tc.match && !errors.Is(err, model.ErrOrderConflict) {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}
