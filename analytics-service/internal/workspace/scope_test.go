package workspace

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

type scopedDB struct {
	t      *testing.T
	checks int
}

func (d *scopedDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *scopedDB) Driver() driver.Driver                        { return d }
func (d *scopedDB) Open(string) (driver.Conn, error)             { return d, nil }
func (d *scopedDB) Begin() (driver.Tx, error)                    { return nil, errors.New("unexpected transaction") }
func (d *scopedDB) Prepare(string) (driver.Stmt, error)          { return nil, errors.New("unexpected prepare") }
func (d *scopedDB) Close() error                                 { return nil }
func (d *scopedDB) check(q string, args []driver.NamedValue) {
	d.t.Helper()
	n := len(args)
	if !strings.Contains(q, "WHERE id = ? AND owner_subject = ? AND game_id = ?") || n < 3 || args[n-2].Value != "alice" || args[n-1].Value != int64(12) {
		d.t.Fatalf("unscoped query: %s %+v", q, args)
	}
	d.checks++
}
func (d *scopedDB) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	d.check(q, args)
	return nil, sql.ErrNoRows
}
func (d *scopedDB) ExecContext(_ context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if strings.Contains(q, "INSERT INTO analytics_ai_session") {
		return nil, &mysql.MySQLError{Number: 1062}
	}
	d.check(q, args)
	return driver.RowsAffected(0), nil
}
func TestExistingIDOutsideWorkspace(t *testing.T) {
	stub := &scopedDB{t: t}
	db := sql.OpenDB(stub)
	defer db.Close()
	store := NewStore(db)
	ctx := context.Background()
	_, readSession := store.GetSession(ctx, "alice", 12, "id")
	_, readCard := store.GetPinned(ctx, "alice", 12, 1)
	for _, err := range []error{readSession, readCard, store.DeletePinned(ctx, "alice", 12, 1), store.DeleteSession(ctx, "alice", 12, "id"), store.SaveSession(ctx, AISession{ID: "id", OwnerSubject: "alice", GameID: 12})} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("expected not found, got %v", err)
		}
	}
	if stub.checks != 6 {
		t.Fatalf("got %d scoped queries", stub.checks)
	}
}
