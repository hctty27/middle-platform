package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"database/sql"

	"github.com/go-sql-driver/mysql"
	"hitall.com/middle-platform/sdk-core/internal/model"
)

// 使用 CI Runner 的隔离 MySQL，测试数据库唯一约束与条件更新。
func TestOrderStoreLifecycle(t *testing.T) {
	dsn := os.Getenv("TEST_SDK_CORE_DB_DSN")
	if dsn == "" {
		t.Skip("TEST_SDK_CORE_DB_DSN not configured")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err = db.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "DROP TABLE IF EXISTS game_order"); err != nil {
		t.Fatal(err)
	}
	defer db.ExecContext(context.Background(), "DROP TABLE IF EXISTS game_order")
	applyOrderTestSchema(t, ctx, dsn)
	repo := NewOrderStore(db)
	roleID, origServerID, currServerID, openID := "role-2147483647", "s1", "s2", "openid"
	source := model.Order{
		AppID: "app1", GameID: 1, Env: "test", GameOrderID: "g1", Amount: 600, Attach: "",
		RoleID: &roleID, OriginalServerID: &origServerID, CurrentServerID: &currServerID, OpenID: &openID,
		GameNotifyURL: "https://game.example.com/notify",
	}
	if err = repo.Register(ctx, source); err != nil {
		t.Fatal(err)
	}
	if err = repo.Register(ctx, source); err != nil {
		t.Fatalf("repeat should be idempotent: %v", err)
	}
	moved := source
	moved.GameNotifyURL = "https://game-new.example.com/notify"
	if err = repo.Register(ctx, moved); err != nil {
		t.Fatalf("URL snapshot changed: %v", err)
	}
	mismatch := source
	mismatch.Amount = 100
	if err = repo.Register(ctx, mismatch); !errors.Is(err, model.ErrOrderConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	duplicateEnv := source
	duplicateEnv.Env = "review"
	if err = repo.Register(ctx, duplicateEnv); err != nil {
		t.Fatalf("review alias should be idempotent: %v", err)
	}
	duplicateEnv.Env = "prod"
	if err = repo.Register(ctx, duplicateEnv); !errors.Is(err, model.ErrOrderConflict) {
		t.Fatalf("production must remain isolated: %v", err)
	}
	found, err := repo.Find(ctx, "app1", "g1")
	if err != nil {
		t.Fatal(err)
	}
	if !found.SameIdentity(source.RoleID, source.OriginalServerID, source.CurrentServerID, source.OpenID) {
		t.Fatal("identity not persisted")
	}
	withoutOpenID := source
	withoutOpenID.OpenID = nil
	if err = repo.Register(ctx, withoutOpenID); !errors.Is(err, model.ErrOrderConflict) {
		t.Fatalf("missing open ID must conflict: %v", err)
	}
	if found.GameID != source.GameID || found.GameNotifyURL != source.GameNotifyURL {
		t.Fatal("snapshot overwritten")
	}
	paidAt := time.Now().UTC().Truncate(time.Second)
	if err = repo.ConfirmPayment(ctx, found.ID, "p1", paidAt, 300, false); err != nil {
		t.Fatal(err)
	}
	if err = repo.ConfirmPayment(ctx, found.ID, "p1", paidAt, 300, false); err != nil {
		t.Fatalf("duplicate payment: %v", err)
	}
	if err = repo.ConfirmPayment(ctx, found.ID, "p2", paidAt, 300, false); !errors.Is(err, model.ErrOrderConflict) {
		t.Fatalf("payment changed: %v", err)
	}
	if err = repo.ConfirmPayment(ctx, found.ID, "p1", paidAt, 200, false); !errors.Is(err, model.ErrOrderConflict) {
		t.Fatalf("payment amount changed: %v", err)
	}
	var storedAmount int64
	if err = db.QueryRowContext(ctx, "SELECT paid_amount FROM game_order WHERE id=?", found.ID).Scan(&storedAmount); err != nil || storedAmount != 300 {
		t.Fatalf("paid amount was not preserved: %d %v", storedAmount, err)
	}
	other := source
	other.GameOrderID = "g2"
	if err = repo.Register(ctx, other); err != nil {
		t.Fatal(err)
	}
	second, err := repo.Find(ctx, "app1", "g2")
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.ConfirmPayment(ctx, second.ID, "p1", paidAt, 300, false); !errors.Is(err, model.ErrOrderConflict) {
		t.Fatalf("platform unique constraint: %v", err)
	}
	// The held order must not be claimed even when a stray schedule exists.
	held := source
	held.GameOrderID = "held"
	if err = repo.Register(ctx, held); err != nil { t.Fatal(err) }
	h, err := repo.Find(ctx, held.AppID, held.GameOrderID)
	if err != nil { t.Fatal(err) }
	if err = repo.ConfirmPayment(ctx, h.ID, "held-platform", paidAt, 300, true); err != nil { t.Fatal(err) }
	if err = repo.ConfirmPayment(ctx, h.ID, "held-platform", paidAt, 300, false); err != nil { t.Fatal(err) }
	h, err = repo.ByID(ctx, h.ID)
	if err != nil || h.PaymentStatus != 1 || h.NotifyStatus != 3 || !h.NextNotifyAt.IsZero() { t.Fatalf("held order: %+v %v", h, err) }
	if _, err = db.ExecContext(ctx, "UPDATE game_order SET next_notify_at=UTC_TIMESTAMP() WHERE id=?", h.ID); err != nil { t.Fatal(err) }
	if got, err := repo.ClaimCandidate(ctx, model.NotifyCandidate{ID:h.ID,GameNotifyURL:h.GameNotifyURL}); err != nil || got != nil { t.Fatalf("held claim: %+v %v", got, err) }
	if err := repo.CompleteNotify(ctx,h.ID,0,nil); !errors.Is(err,model.ErrNotifyResultNotApplied) { t.Fatalf("held completion: %v",err) }
	if _, err = db.ExecContext(ctx, "UPDATE game_order SET notify_status=4,last_notify_error='verified abnormal' WHERE id=?", h.ID); err != nil { t.Fatal(err) }
	if err = repo.ConfirmPayment(ctx, h.ID, "held-platform", paidAt, 300, false); err != nil { t.Fatal(err) }
	h, err = repo.ByID(ctx, h.ID)
	if err != nil || h.NotifyStatus != 4 { t.Fatalf("rejected callback changed state: %+v %v", h, err) }
	if got, err := repo.ClaimCandidate(ctx, model.NotifyCandidate{ID:h.ID,GameNotifyURL:h.GameNotifyURL}); err != nil || got != nil { t.Fatalf("rejected claim: %+v %v", got, err) }
	if err := repo.CompleteNotify(ctx,h.ID,0,nil); !errors.Is(err,model.ErrNotifyResultNotApplied) { t.Fatalf("rejected completion: %v",err) }
	claimed, err := repo.ClaimDue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if claimed == nil || claimed.ID != found.ID {
		t.Fatal("missing due job")
	}
	again, err := repo.ClaimDue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again != nil {
		t.Fatal("job claimed twice")
	}
	if claimed.NotifyAttempts != 1 {
		t.Fatalf("expected lease token=1, got %d", claimed.NotifyAttempts)
	}
	if err = repo.CompleteNotify(ctx, found.ID, claimed.NotifyAttempts, nil); err != nil {
		t.Fatal(err)
	}
	if err = repo.CompleteNotify(ctx, found.ID, claimed.NotifyAttempts, errors.New("late failure")); !errors.Is(err, model.ErrNotifyResultNotApplied) {
		t.Fatalf("terminal order must reject stale completion, got %v", err)
	}
	current, err := repo.ByID(ctx, found.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.PaymentStatus != 1 || current.NotifyStatus != 1 {
		t.Fatal("terminal success overwritten")
	}
	noMore, err := repo.ClaimDue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if noMore != nil {
		t.Fatal("successful notification retried")
	}
}

// Only the isolated fixture loader may execute multi-statement migration files.
// The order stores keep the original connection settings.
func applyOrderTestSchema(t *testing.T, ctx context.Context, dsn string) {
	t.Helper()
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MultiStatements = true
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	defer db.Close()

	for _, name := range []string{
		"V0001__add_game_order.sql",
		"V0025__config_center_order_identity.sql",
		"V0041__game_order_identity_expand.sql",
		"V0043__game_order_identity_drop_legacy.sql",
		"V0045__game_order_product.sql",
	} {
		script, err := os.ReadFile(filepath.Join("..", "..", "..", "db", "incremental", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, string(script)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for _, stmt := range []string{
		"ALTER TABLE game_order ADD COLUMN paid_amount BIGINT UNSIGNED DEFAULT NULL",
		"ALTER TABLE game_order DROP CHECK chk_order_notify",
		"ALTER TABLE game_order ADD CONSTRAINT chk_order_notify CHECK (notify_status IN (0,1,2,3,4))",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
}
