package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"hitall.com/middle-platform/config-center/internal/model"
	"hitall.com/middle-platform/config-center/internal/service"
	"hitall.com/middle-platform/config-center/internal/webhook"
	"hitall.com/middle-platform/shared/signature"
)

// TestDatabaseErrorMapsUniqueConstraints 验证唯一索引冲突转换为明确的业务错误。
func TestDatabaseErrorMapsUniqueConstraints(t *testing.T) {
	cases := []struct {
		message string
		target  error
	}{
		{"Duplicate entry 'x' for key 'uq_config_node_sibling'", ErrDuplicateCode},
		{"Duplicate entry 'x' for key 'uq_channel_app_code'", ErrDuplicateCode},
		{"Duplicate entry 'x' for key 'code'", ErrDuplicateCode},
		{"Duplicate entry 'x' for key 'uq_config_subscriber_signing_secret'", ErrDuplicateSecret},
		{"Duplicate entry 'x' for key 'other_unique'", ErrDuplicateValue},
	}
	for _, test := range cases {
		err := databaseError(&mysql.MySQLError{Number: 1062, Message: test.message})
		if !errors.Is(err, ErrConflict) || !errors.Is(err, test.target) {
			t.Fatalf("databaseError(%q) = %v, want conflict and %v", test.message, err, test.target)
		}
	}
}

// TestWriteValidation 验证创建与更新请求的基础业务约束。
func TestWriteValidation(t *testing.T) {
	status := 1
	for _, n := range []CreateNodeRequest{
		{NodeType: "channel", Code: "a", Name: "A", Status: &status, Config: "{}"},
		{NodeType: "game", ParentID: 2, Code: "a", Name: "A", Status: &status, Config: "{}"},
		{NodeType: "game", Code: "a", Name: "A", Status: &status, Config: "not-json"},
		{NodeType: "game", Code: "", Name: "A", Status: &status, Config: "{}"},
	} {
		if service.ValidateCreate(n) == nil {
			t.Fatalf("should reject %+v", n)
		}
	}
	for _, raw := range []string{
		"http://user:pass@localhost/callback",
		"http://169.254.169.254/metadata",
		"https://metadata.google.internal/metadata",
		"file:///etc/passwd",
	} {
		if webhook.ValidateCallback(raw) == nil {
			t.Fatalf("should reject callback %q", raw)
		}
	}
}

// TestWebhookSignature 验证回调消息使用订阅者独立 HMAC-SHA256 密钥。
func TestWebhookSignature(t *testing.T) {
	const secret = "integration-secret-0123456789abcdef0123456789abcdef"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/internal/config/callback" {
			t.Errorf("invalid webhook request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read webhook body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if !signature.VerifySubscriberHMACRequest(r, secret, body, time.Now()) {
			t.Errorf("invalid HMAC-SHA256 signature")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if string(body) != `{"epoch":"test-epoch","revision":17}` {
			t.Errorf("unexpected webhook body: %s", body)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	d := webhook.NewDispatcher(nil)
	err := d.Send(context.Background(), webhook.Delivery{
		Code: "access-integration", URL: server.URL + "/internal/config/callback", Secret: secret, Epoch: "test-epoch", Revision: 17,
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestDatabaseWriteAndWebhookIntegration 覆盖节点写入、版本递增及回调投递的数据库集成流程。
func TestDatabaseWriteAndWebhookIntegration(t *testing.T) {
	raw := os.Getenv("TEST_CONFIG_DB_DSN")
	if raw == "" {
		t.Skip("TEST_CONFIG_DB_DSN not set")
	}
	dsn, err := mysql.ParseDSN(raw)
	if err != nil {
		t.Fatal(err)
	}
	// Absolutely never run destructive setup against an arbitrary database.
	if dsn.DBName != "config_center_go_test" {
		t.Fatalf("integration database must be config_center_go_test, got %q", dsn.DBName)
	}
	dsn.ParseTime, dsn.Loc = true, time.UTC
	db, err := sql.Open("mysql", dsn.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	for _, statement := range integrationSchema {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	defer func() {
		for _, name := range []string{"sdk_service_channel", "sdk_service", "sdk_channel_app", "config_subscriber_delivery_state", "config_subscriber", "config_node_change_log", "config_node", "config_revision"} {
			if _, err := db.ExecContext(context.Background(), "DROP TABLE IF EXISTS "+name); err != nil {
				t.Log(err)
			}
		}
	}()
	store := &Store{DB: db}
	enabled := 1
	game, err := store.Create(ctx, CreateNodeRequest{NodeType: "game", MarketType: func() *string { v := "overseas"; return &v }(), Code: "g1", Name: "Game", Status: &enabled, Config: `{"x":1}`})
	if err != nil {
		t.Fatal(err)
	}
	if game.MarketType == nil || *game.MarketType != "overseas" {
		t.Fatalf("game market not persisted: %+v", game)
	}
	regionEnv := "test"
	region, err := store.Create(ctx, CreateNodeRequest{ParentID: game.ID, NodeType: "region", EnvType: &regionEnv, Code: "r1", Name: "Region", Status: &enabled, Config: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	if region.EnvType == nil || *region.EnvType != "test" {
		t.Fatalf("region env not persisted: %+v", region)
	}
	filtered, err := store.Children(ctx, game.ID, 1, 20, "", "test")
	if err != nil || len(filtered.Items) != 1 || filtered.Items[0].EnvType == nil {
		t.Fatalf("region env filter: %+v, %v", filtered, err)
	}
	group, err := store.Create(ctx, CreateNodeRequest{ParentID: region.ID, NodeType: "server_group", Code: "s1", Name: "Group", Status: &enabled, Config: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateChannelApp(ctx, model.CreateChannelAppRequest{GameID: game.ID, Code: "a1", Name: "App", Status: &enabled, Config: `{"x":1}`, TestServerGroupID: &group.ID})
	if err != nil {
		t.Fatal(err)
	}
	if app.TestServerGroupID == nil || *app.TestServerGroupID != group.ID {
		t.Fatalf("binding not saved: %+v", app)
	}
	rejected := "prod"
	_, err = store.Update(ctx, region.ID, UpdateNodeRequest{EnvType: &rejected, Name: region.Name, Status: &enabled, Config: "{}"})
	if !errors.Is(err, ErrConflict) || !errors.Is(err, ErrRegionEnvInUse) {
		t.Fatalf("changing a test-bound region to prod should conflict: %v", err)
	}
	// 测试大区可以升级为测试提审；原测试绑定继续有效，且同一区服组可同时绑定提审。
	shared := "test_review"
	region, err = store.Update(ctx, region.ID, UpdateNodeRequest{EnvType: &shared, Name: region.Name, Status: &enabled, Config: "{}"})
	if err != nil || region.EnvType == nil || *region.EnvType != shared {
		t.Fatalf("changing a test-bound region to test_review should succeed: %+v, %v", region, err)
	}
	app, err = store.UpdateChannelApp(ctx, app.ID, model.UpdateChannelAppRequest{
		Name: app.Name, Status: &enabled, Config: app.Config, Remark: app.Remark,
		TestServerGroupID: &group.ID, ReviewServerGroupID: &group.ID,
	})
	if err != nil {
		t.Fatalf("binding one test_review group to test and review should succeed: %v", err)
	}
	for _, env := range []string{"test", "review"} {
		options, optionErr := store.ServerGroupOptions(ctx, game.ID, env, "")
		if optionErr != nil {
			t.Fatalf("%s options: %v", env, optionErr)
		}
		found := false
		for _, option := range options {
			if option.ID == group.ID {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("test_review group %d missing from %s options: %+v", group.ID, env, options)
		}
	}
	filtered, err = store.Children(ctx, game.ID, 1, 20, "", "test_review")
	if err != nil || len(filtered.Items) != 1 || filtered.Items[0].EnvType == nil || *filtered.Items[0].EnvType != "test_review" {
		t.Fatalf("test_review region filter: %+v, %v", filtered, err)
	}
	// 当同一大区已有提审绑定时，改回纯测试类型必须被拒绝。
	_, err = store.Update(ctx, region.ID, UpdateNodeRequest{EnvType: func() *string { v := "test"; return &v }(), Name: region.Name, Status: &enabled, Config: "{}"})
	if !errors.Is(err, ErrConflict) || !errors.Is(err, ErrRegionEnvInUse) {
		t.Fatalf("changing a test_review region with review binding to test should conflict: %v", err)
	}
	// 未绑定时所有服务默认关闭，显式渠道开启、关闭和全局开关均须保留。
	if _, err = db.ExecContext(ctx, `INSERT INTO sdk_service (id,code,name,enabled)
      VALUES (500,'user_check','用户核验',1), (501,'event_report','事件上报',1)`); err != nil {
		t.Fatal(err)
	}
	checkServices := func(userEnabled, userEffective, eventEnabled bool) {
		t.Helper()
		items, err := store.SDKChannelServices(ctx, app.ID, "test")
		if err != nil || len(items) != 2 || items[0].Code != "user_check" ||
			items[0].Enabled != userEnabled || items[0].EffectiveEnabled != userEffective ||
			items[1].Code != "event_report" || items[1].Enabled != eventEnabled {
			t.Fatalf("channel service defaults: %+v %v", items, err)
		}
	}
	checkServices(false, false, false)
	if err = store.UpsertSDKChannelService(ctx, app.ID, 500, "test", false, json.RawMessage(`{"keep":true}`)); err != nil {
		t.Fatal(err)
	}
	checkServices(false, false, false)
	if err = store.UpsertSDKChannelService(ctx, app.ID, 500, "test", true, json.RawMessage("{}")); err != nil {
		t.Fatal(err)
	}
	checkServices(true, true, false)
	if err = store.UpdateSDKService(ctx, 500, false); err != nil {
		t.Fatal(err)
	}
	checkServices(true, false, false)
	if err = store.UpdateSDKService(ctx, 500, true); err != nil {
		t.Fatal(err)
	}
	checkServices(true, true, false)
	// 每个渠道包独立启用已实现的事件上报功能。
	if err = store.UpsertSDKChannelService(ctx, app.ID, 501, "test", true, json.RawMessage("{}")); err != nil {
		t.Fatal(err)
	}
	services, err := store.SDKChannelServices(ctx, app.ID, "test")
	if err != nil || len(services) != 2 || services[1].Code != "event_report" || !services[1].EffectiveEnabled {
		t.Fatalf("channel event binding: %+v %v", services, err)
	}
	if err = store.UpsertSDKChannelService(ctx, app.ID, 501, "invalid", true, json.RawMessage("{}")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid service environment accepted: %v", err)
	}

	if _, err = store.UpdateChannelApp(ctx, app.ID, model.UpdateChannelAppRequest{Name: app.Name, Status: &enabled, Config: app.Config, ProdServerGroupID: &group.ID, TestServerGroupID: &group.ID}); !errorsIs(err, ErrInvalid) {
		t.Fatalf("cross-environment binding accepted: %v", err)
	}
	// 渠道绑定存在时快照仍仅包含节点，不能暴露渠道应用配置。
	boundSnapshot, err := store.Snapshot(ctx)
	if err != nil || len(boundSnapshot.Nodes) != 3 || boundSnapshot.Revision != 4 {
		t.Fatalf("snapshot: %+v %v", boundSnapshot, err)
	}
	payload, err := json.Marshal(boundSnapshot)
	if err != nil || strings.Contains(string(payload), "channelApps") || strings.Contains(string(payload), "bindings") {
		t.Fatalf("channel data leaked into snapshot: %s %v", payload, err)
	}
	if _, err := store.CreateChannelApp(ctx, model.CreateChannelAppRequest{GameID: game.ID, Code: "a1", Name: "Duplicate", Status: &enabled, Config: "{}"}); !errorsIs(err, ErrConflict) {
		t.Fatalf("expected duplicate app conflict, got %v", err)
	}
	initial, err := store.Revision(ctx)
	if err != nil || initial.Revision != 4 {
		t.Fatalf("revision after region environment update: %+v %v", initial, err)
	}
	_, err = store.Update(ctx, group.ID, UpdateNodeRequest{Name: group.Name, Status: &enabled, Config: "{ }"})
	if err != nil {
		t.Fatal(err)
	}
	same, err := store.Revision(ctx)
	if err != nil || same.Revision != initial.Revision {
		t.Fatalf("node no-op changed revision: %+v %v", same, err)
	}
	_, err = store.UpdateChannelApp(ctx, app.ID, model.UpdateChannelAppRequest{Name: "Updated App", Status: &enabled, Config: `{"x":3}`, TestServerGroupID: &group.ID})
	if err != nil {
		t.Fatal(err)
	}
	channelRevision, err := store.Revision(ctx)
	if err != nil || channelRevision != initial {
		t.Fatalf("channel write changed cursor: %+v vs %+v (%v)", channelRevision, initial, err)
	}
	if err := store.Delete(ctx, game.ID); !errorsIs(err, ErrGameHasRegions) || !errorsIs(err, ErrConflict) {
		t.Fatalf("expected game region constraint, got: %v", err)
	}
	if err := store.Delete(ctx, region.ID); !errorsIs(err, ErrRegionHasServerGroups) || !errorsIs(err, ErrConflict) {
		t.Fatalf("expected region server-group constraint, got: %v", err)
	}
	if err := store.Delete(ctx, group.ID); !errorsIs(err, ErrServerGroupInUse) || !errorsIs(err, ErrConflict) {
		t.Fatalf("expected bound group constraint, got: %v", err)
	}
	if err := store.DeleteChannelApp(ctx, app.ID); !errorsIs(err, ErrConflict) {
		t.Fatalf("expected bound app conflict: %v", err)
	}
	if _, err := store.UpdateChannelApp(ctx, app.ID, model.UpdateChannelAppRequest{Name: "Updated App", Status: &enabled, Config: `{"x":3}`}); err != nil {
		t.Fatalf("clear environment binding: %v", err)
	}
	if err := store.DeleteChannelApp(ctx, app.ID); err != nil {
		t.Fatalf("delete app: %v", err)
	}
	var remainingBindings int
	if err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sdk_service_channel WHERE service_id=501").Scan(&remainingBindings); err != nil {
		t.Fatal(err)
	}
	if remainingBindings != 0 {
		t.Fatalf("deleted channel still bound: %d", remainingBindings)
	}

	finalRevision, err := store.Revision(ctx)
	if err != nil || finalRevision != initial {
		t.Fatalf("channel delete changed cursor: %+v vs %+v (%v)", finalRevision, initial, err)
	}
	changeList, err := store.Changes(ctx, 0, 100)
	if err != nil || len(changeList) != 4 {
		t.Fatalf("unexpected change log: count=%d err=%v", len(changeList), err)
	}
	snap, err := store.Snapshot(ctx)
	if err != nil || snap.Revision != 4 || len(snap.Nodes) != 3 {
		t.Fatalf("snapshot: %+v %v", snap, err)
	}
	subscribers, err := store.Subscribers(ctx)
	if err != nil || len(subscribers) != 0 {
		t.Fatalf("initial subscribers: %+v %v", subscribers, err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusAccepted) }))
	defer server.Close()
	if err := store.CreateSubscriber(ctx, CreateSubscriberRequest{Code: "access-1", CallbackURL: server.URL + "/internal/config/callback", Secret: "test-subscriber-secret-0123456789abcdef"}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateSubscriber(ctx, CreateSubscriberRequest{Code: "access-duplicate", CallbackURL: server.URL + "/duplicate", Secret: "test-subscriber-secret-0123456789abcdef"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate subscriber signing secret should conflict: %v", err)
	}
	var subscriberID int64
	if err := db.QueryRowContext(ctx, "SELECT id FROM config_subscriber WHERE code='access-1'").Scan(&subscriberID); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSubscriber(ctx, subscriberID, UpdateSubscriberRequest{
		CallbackURL: server.URL + "/updated",
	}); err != nil {
		t.Fatal(err)
	}
	var storedSecret, storedURL string
	if err := db.QueryRowContext(ctx, "SELECT signing_secret,callback_url FROM config_subscriber WHERE id=?", subscriberID).
		Scan(&storedSecret, &storedURL); err != nil {
		t.Fatal(err)
	}
	if storedSecret != "test-subscriber-secret-0123456789abcdef" || storedURL != server.URL+"/updated" {
		t.Fatalf("blank secret must be retained: secret=%q url=%q", storedSecret, storedURL)
	}
	if err := store.UpdateSubscriber(ctx, subscriberID, UpdateSubscriberRequest{
		CallbackURL: server.URL + "/updated", Secret: "rotated-subscriber-secret-0123456789abcdef",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT signing_secret FROM config_subscriber WHERE id=?", subscriberID).Scan(&storedSecret); err != nil {
		t.Fatal(err)
	}
	if storedSecret != "rotated-subscriber-secret-0123456789abcdef" {
		t.Fatalf("secret rotation failed: %q", storedSecret)
	}
	resolvedSecret, subscriberEnabled, err := store.SubscriberSecret(ctx, "access-1")
	if err != nil || !subscriberEnabled || resolvedSecret != storedSecret {
		t.Fatalf("subscriber signing credential lookup: enabled=%v secret=%q err=%v", subscriberEnabled, resolvedSecret, err)
	}
	if _, active, err := store.SubscriberSecret(ctx, "missing-access"); err != nil || active {
		t.Fatalf("unknown subscriber should be inactive: active=%v err=%v", active, err)
	}
	if err := store.SetSubscriberEnabled(ctx, subscriberID, false); err != nil {
		t.Fatal(err)
	}
	disabledJob, err := webhook.NewDispatcher(db).Claim(ctx)
	if err != nil || disabledJob != nil {
		t.Fatalf("disabled subscriber must not be claimed: %+v %v", disabledJob, err)
	}
	if _, active, err := store.SubscriberSecret(ctx, "access-1"); err != nil || active {
		t.Fatalf("disabled subscriber must not authenticate: active=%v err=%v", active, err)
	}
	if err := store.SetSubscriberEnabled(ctx, subscriberID, true); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSubscriber(ctx, subscriberID, UpdateSubscriberRequest{CallbackURL: "file:///etc/passwd"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid callback URL accepted: %v", err)
	}
	if err := store.UpdateSubscriber(ctx, 999999, UpdateSubscriberRequest{CallbackURL: server.URL + "/missing"}); !errors.Is(err, model.ErrSubscriberNotFound) {
		t.Fatalf("missing subscriber update should return not found: %v", err)
	}
	if err := store.SetSubscriberEnabled(ctx, 999999, false); !errors.Is(err, model.ErrSubscriberNotFound) {
		t.Fatalf("missing subscriber status update should return not found: %v", err)
	}
	if err := store.CreateSubscriber(ctx, CreateSubscriberRequest{Code: "access-delete", CallbackURL: server.URL + "/delete", Secret: "delete-subscriber-secret-0123456789abcdef"}); err != nil {
		t.Fatal(err)
	}
	var deleteID int64
	if err := db.QueryRowContext(ctx, "SELECT id FROM config_subscriber WHERE code='access-delete'").Scan(&deleteID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteSubscriber(ctx, deleteID); err != nil {
		t.Fatal(err)
	}
	var orphanStates int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM config_subscriber_delivery_state WHERE subscriber_id=?", deleteID).Scan(&orphanStates); err != nil {
		t.Fatal(err)
	}
	if orphanStates != 0 {
		t.Fatalf("delivery state was not cascaded: %d", orphanStates)
	}
	if err := store.DeleteSubscriber(ctx, deleteID); !errors.Is(err, model.ErrSubscriberNotFound) {
		t.Fatalf("missing subscriber delete should return not found: %v", err)
	}
	dispatcher := webhook.NewDispatcher(db)
	job, err := dispatcher.Claim(ctx)
	if err != nil || job == nil {
		t.Fatalf("claim: %+v %v", job, err)
	}
	duplicate, err := dispatcher.Claim(ctx)
	if err != nil || duplicate != nil {
		t.Fatalf("double claim: %+v %v", duplicate, err)
	}
	if err := dispatcher.Send(ctx, *job); err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.Delivered(ctx, *job); err != nil {
		t.Fatal(err)
	}
	duplicate, err = dispatcher.Claim(ctx)
	if err != nil || duplicate != nil {
		t.Fatalf("acknowledged claim: %+v %v", duplicate, err)
	}
	subscribers, err = store.Subscribers(ctx)
	if err != nil || len(subscribers) != 1 || subscribers[0].AcknowledgedRevision != 4 {
		t.Fatalf("acknowledgment: %+v %v", subscribers, err)
	}

	// Worker 已经运行、当前订阅者已全部确认后，再创建新的订阅者。
	// 不重启 Worker，下一轮数据库查询应自动领取新增订阅者。
	workerCtx, stopWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		webhook.NewDispatcher(db).Run(workerCtx)
	}()
	time.Sleep(150 * time.Millisecond) // 让常驻 Worker 先完成一次空队列检查。
	if err := store.CreateSubscriber(ctx, CreateSubscriberRequest{
		Code: "access-late", CallbackURL: server.URL + "/internal/config/callback", Secret: "late-subscriber-secret-0123456789abcdef",
	}); err != nil {
		stopWorker()
		<-workerDone
		t.Fatal(err)
	}
	deadline := time.Now().Add(8 * time.Second)
	lateDelivered := false
	for time.Now().Before(deadline) {
		current, readErr := store.Subscribers(ctx)
		if readErr != nil {
			t.Fatal(readErr)
		}
		for _, sub := range current {
			if sub.Code == "access-late" && sub.AcknowledgedRevision == initial.Revision {
				lateDelivered = true
				break
			}
		}
		if lateDelivered {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	stopWorker()
	select {
	case <-workerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("webhook worker did not shut down")
	}
	if !lateDelivered {
		t.Fatal("subscriber added after worker start was never delivered")
	}
	// 不让这个额外订阅者影响下面已有的多实例领取测试。
	if _, err := db.ExecContext(ctx, "UPDATE config_subscriber SET enabled=0 WHERE code='access-late'"); err != nil {
		t.Fatal(err)
	}

	// Every concurrent writer must receive exactly one monotonically increasing revision.
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := range 12 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := store.Create(ctx, CreateNodeRequest{
				NodeType: "game", Code: fmt.Sprintf("concurrent-%d", i),
				Name: fmt.Sprintf("Concurrent %d", i), Status: &enabled, Config: "{}",
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	all, err := store.Changes(ctx, 0, 100)
	if err != nil || len(all) != 16 {
		t.Fatalf("concurrent change log count = %d, err = %v", len(all), err)
	}
	for i, event := range all {
		if event.Revision != int64(i+1) {
			t.Fatalf("revision gap at %d: %d", i, event.Revision)
		}
	}

	// Two Go instances must never claim the same pending subscriber concurrently.
	first, second := webhook.NewDispatcher(db), webhook.NewDispatcher(db)
	type claimResult struct {
		job *webhook.Delivery
		err error
	}
	claims := make(chan claimResult, 2)
	var claimWG sync.WaitGroup
	for _, d := range []*webhook.Dispatcher{first, second} {
		claimWG.Add(1)
		go func(d *webhook.Dispatcher) {
			defer claimWG.Done()
			job, err := d.Claim(ctx)
			claims <- claimResult{job, err}
		}(d)
	}
	claimWG.Wait()
	close(claims)
	successful := 0
	for result := range claims {
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.job != nil {
			successful++
			if err := first.Delivered(ctx, *result.job); err != nil {
				t.Fatal(err)
			}
		}
	}
	if successful != 1 {
		t.Fatalf("expected exactly one lease holder, got %d", successful)
	}
	// 渠道 Code 在不同游戏之间也不得重复，由数据库唯一索引兜底。
	otherGame, err := store.Create(ctx, CreateNodeRequest{NodeType: "game", Code: "g2", Name: "Other Game", Status: &enabled, Config: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.CreateChannelApp(ctx, model.CreateChannelAppRequest{GameID: game.ID, Code: "cross-game-unique", Name: "App", Status: &enabled, Config: "{}"}); err != nil {
		t.Fatal(err)
	}
	if _, err = store.CreateChannelApp(ctx, model.CreateChannelAppRequest{GameID: otherGame.ID, Code: "cross-game-unique", Name: "Duplicate", Status: &enabled, Config: "{}"}); !errorsIs(err, ErrConflict) {
		t.Fatalf("expected global channel code conflict, got %v", err)
	}

	// 已解除绑定的大区即使仍有区服组，也可以变更环境；版本和增量事件必须同步。
	t.Run("region environment change", func(t *testing.T) {
		update := func(node Node, env string) (Node, error) {
			return store.Update(ctx, node.ID, UpdateNodeRequest{EnvType: &env, Name: node.Name, Status: &enabled, Config: node.Config})
		}
		assertChange := func(node Node, env string) Node {
			t.Helper()
			before, err := store.Revision(ctx)
			if err != nil {
				t.Fatal(err)
			}
			updated, err := update(node, env)
			if err != nil || updated.EnvType == nil || *updated.EnvType != env {
				t.Fatalf("change region environment to %s: %+v %v", env, updated, err)
			}
			after, err := store.Revision(ctx)
			if err != nil || after.Revision != before.Revision+1 {
				t.Fatalf("environment change revision: before=%+v after=%+v err=%v", before, after, err)
			}
			events, err := store.Changes(ctx, before.Revision, 100)
			if err != nil || len(events) != 1 || events[0].NodeID != node.ID || events[0].Operation != "UPSERT" {
				t.Fatalf("environment change event: %+v %v", events, err)
			}
			return updated
		}
		region = assertChange(region, "prod")
		region = assertChange(region, "review")
		// 分别覆盖正式、测试、提审三个绑定字段；拒绝修改和同环境保存均不得递增版本。
		for _, env := range []string{"prod", "test", "review"} {
			if *region.EnvType != env {
				region = assertChange(region, env)
			}
			input := model.CreateChannelAppRequest{GameID: game.ID, Code: "env-guard-"+env, Name: "Env guard", Status: &enabled, Config: "{}"}
			switch env {
			case "prod":
				input.ProdServerGroupID = &group.ID
			case "test":
				input.TestServerGroupID = &group.ID
			case "review":
				input.ReviewServerGroupID = &group.ID
			}
			boundApp, err := store.CreateChannelApp(ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			before, err := store.Revision(ctx)
			if err != nil {
				t.Fatal(err)
			}
			target := "test"
			if env == target {
				target = "prod"
			}
			if _, err = update(region, target); !errors.Is(err, ErrConflict) || !errors.Is(err, ErrRegionEnvInUse) {
				t.Fatalf("bound %s region changed: %v", env, err)
			}
			unchanged, err := update(region, env)
			if err != nil || unchanged.EnvType == nil || *unchanged.EnvType != env {
				t.Fatalf("same environment rejected: %+v %v", unchanged, err)
			}
			after, err := store.Revision(ctx)
			if err != nil || before != after {
				t.Fatalf("rejected or unchanged environment changed revision: %+v %+v %v", before, after, err)
			}
			if _, err = store.UpdateChannelApp(ctx, boundApp.ID, model.UpdateChannelAppRequest{Name: boundApp.Name, Status: &enabled, Config: boundApp.Config}); err != nil {
				t.Fatal(err)
			}
			region = assertChange(region, target)
		}
		env := "test"
		empty, err := store.Create(ctx, CreateNodeRequest{ParentID: otherGame.ID, NodeType: "region", EnvType: &env, Code: "empty", Name: "Empty", Status: &enabled, Config: "{}"})
		if err != nil {
			t.Fatal(err)
		}
		empty = assertChange(empty, "prod")
		// 历史未分类大区首次设置环境仍然允许。
		if _, err := db.ExecContext(ctx, "UPDATE config_node SET env_type=NULL WHERE id=?", empty.ID); err != nil {
			t.Fatal(err)
		}
		assertChange(empty, "review")
	})
}

func errorsIs(err, target error) bool {
	return errors.Is(err, target)
}

var integrationSchema = []string{
	`DROP TABLE IF EXISTS sdk_service_channel`,
	`DROP TABLE IF EXISTS sdk_service`,
	`DROP TABLE IF EXISTS sdk_channel_app_binding`,
	`DROP TABLE IF EXISTS sdk_channel_app`,
	`DROP TABLE IF EXISTS config_subscriber_delivery_state`,
	`DROP TABLE IF EXISTS config_subscriber`,
	`DROP TABLE IF EXISTS config_node_change_log`,
	`DROP TABLE IF EXISTS config_node`,
	`DROP TABLE IF EXISTS config_revision`,
	`CREATE TABLE config_revision (
		id TINYINT PRIMARY KEY,revision BIGINT NOT NULL,epoch CHAR(36) NOT NULL,
		CONSTRAINT chk_config_revision_singleton CHECK(id=1)
	) ENGINE=InnoDB`,
	`INSERT INTO config_revision(id,revision,epoch) VALUES(1,0,UUID())`,
	`CREATE TABLE config_node (
		id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
		game_id BIGINT NULL,region_id BIGINT NULL,
		node_type VARCHAR(20) NOT NULL,env_type VARCHAR(16) NULL,market_type VARCHAR(16) NULL,code VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
		name VARCHAR(128) NOT NULL,status TINYINT NOT NULL DEFAULT 1,config JSON NOT NULL,
		remark VARCHAR(500),created_at DATETIME(3) NOT NULL,updated_at DATETIME(3) NOT NULL,
		CONSTRAINT chk_config_node_type CHECK(node_type IN ('game','region','server_group')),
		CONSTRAINT chk_config_node_status CHECK(status IN(0,1)),
        CONSTRAINT chk_config_node_env_type CHECK(
            (node_type='region' AND (env_type IS NULL OR env_type IN ('test','review','prod','test_review')))
            OR (node_type<>'region' AND env_type IS NULL)
        ),
        CONSTRAINT chk_config_node_market_type CHECK(
            (node_type='game' AND market_type IS NOT NULL AND market_type IN ('domestic','overseas'))
            OR (node_type<>'game' AND market_type IS NULL)
        ),
		CONSTRAINT chk_config_node_ancestry CHECK(
			(node_type='game' AND game_id IS NULL AND region_id IS NULL)
			OR (node_type='region' AND COALESCE(game_id,0)>0 AND region_id IS NULL)
			OR (node_type='server_group' AND COALESCE(game_id,0)>0 AND COALESCE(region_id,0)>0)
		),
		UNIQUE KEY uq_config_node_sibling(node_type,code,((COALESCE(region_id,game_id,0)))),
		KEY idx_config_node_game_type(game_id,node_type),KEY idx_config_node_region_type(region_id,node_type)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
	`CREATE TABLE sdk_service (
        id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
        code VARCHAR(64) COLLATE utf8mb4_bin NOT NULL UNIQUE,
        name VARCHAR(100) NOT NULL,
        description VARCHAR(500) NOT NULL DEFAULT '',
        enabled TINYINT NOT NULL DEFAULT 1,
        created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
        updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
        CONSTRAINT chk_sdk_service_enabled CHECK(enabled IN (0,1))
    ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	`CREATE TABLE sdk_service_channel (
        id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
        service_id BIGINT NOT NULL,
        channel_app_id BIGINT NOT NULL,
        env VARCHAR(16) COLLATE utf8mb4_bin NOT NULL,
        enabled TINYINT NOT NULL DEFAULT 0,
        config JSON NOT NULL,
        created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
        updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
        UNIQUE KEY uk_sdk_service_channel(service_id,channel_app_id,env),
        FOREIGN KEY(service_id) REFERENCES sdk_service(id)
    ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	`CREATE TABLE sdk_channel_app (
		id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,game_id BIGINT NOT NULL,
		code VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,name VARCHAR(128) NOT NULL,
		status TINYINT NOT NULL,config JSON NOT NULL,remark VARCHAR(500) NULL,
        prod_server_group_id BIGINT NULL,test_server_group_id BIGINT NULL,review_server_group_id BIGINT NULL,
        created_at DATETIME(3) NOT NULL,updated_at DATETIME(3) NOT NULL,
        UNIQUE KEY uq_channel_app_code(code)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
	`CREATE TABLE config_node_change_log(
		revision BIGINT NOT NULL PRIMARY KEY,node_id BIGINT NOT NULL,operation VARCHAR(10) NOT NULL,
		created_at DATETIME(3) NOT NULL,KEY idx_change_node(node_id),
		CONSTRAINT chk_change_operation CHECK(operation IN ('UPSERT','DELETE'))
	) ENGINE=InnoDB`,
	`CREATE TABLE config_subscriber(
		id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,code VARCHAR(128) COLLATE utf8mb4_bin NOT NULL UNIQUE,
		callback_url VARCHAR(1024) NOT NULL,signing_secret VARCHAR(255) COLLATE utf8mb4_bin NOT NULL,enabled TINYINT NOT NULL DEFAULT 1,
		created_at DATETIME(3) NOT NULL,updated_at DATETIME(3) NOT NULL,
		UNIQUE KEY uq_config_subscriber_signing_secret(signing_secret)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	`CREATE TABLE config_subscriber_delivery_state(
		subscriber_id BIGINT NOT NULL PRIMARY KEY,acknowledged_revision BIGINT NOT NULL DEFAULT 0,
		acknowledged_epoch CHAR(36) NULL,lease_owner VARCHAR(64) NULL,lease_until DATETIME(3) NULL,
		next_attempt_at DATETIME(3) NOT NULL,failure_count INT NOT NULL DEFAULT 0,last_error VARCHAR(500) NULL,
		updated_at DATETIME(3) NOT NULL,
		FOREIGN KEY(subscriber_id) REFERENCES config_subscriber(id) ON DELETE CASCADE
	) ENGINE=InnoDB`,
}
