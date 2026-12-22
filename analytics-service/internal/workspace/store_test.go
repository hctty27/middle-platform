package workspace

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestMapDBError(t *testing.T) {
	if !errors.Is(mapDBError(sql.ErrNoRows), ErrNotFound) {
		t.Fatal("expected ErrNotFound for sql.ErrNoRows")
	}
	if !errors.Is(mapDBError(&mysql.MySQLError{Number: 1146, Message: "missing"}), ErrWorkspaceNotInitialized) {
		t.Fatal("expected ErrWorkspaceNotInitialized for MySQL 1146")
	}
	other := errors.New("boom")
	if mapDBError(other) != other {
		t.Fatal("unexpected error wrapping")
	}
}

func TestNilStoreReturnsNotInitialized(t *testing.T) {
	var s *Store
	if _, err := s.ListPinned(context.Background(), "u", 1); !errors.Is(err, ErrWorkspaceNotInitialized) {
		t.Fatalf("got %v, want ErrWorkspaceNotInitialized", err)
	}
	if _, err := s.ListSessions(context.Background(), "u", 1); !errors.Is(err, ErrWorkspaceNotInitialized) {
		t.Fatalf("got %v, want ErrWorkspaceNotInitialized", err)
	}
}
