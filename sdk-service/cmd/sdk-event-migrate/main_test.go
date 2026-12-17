package main

import (
	"io"
	"testing"
)

func TestMigrationAllFlags(t *testing.T) {
	for _, mode := range []string{"preflight", "history"} {
		m, err := options([]string{"-all", "-mode", mode}, io.Discard)
		if err != nil || !m.All || m.Directory != "migration-state/all" || m.Pause.Milliseconds() != 100 {
			t.Fatal(m, err)
		}
	}
	for _, args := range [][]string{{"-mode", "reverse", "-approve-reverse"}, {"-mode", "verify"}, {"-mode", "history", "-channel-app-id", "1"}, {"-mode", "history", "-env", "prod"}, {"-mode", "preflight", "-from", "2026-01-01T00:00:00Z"}, {"-mode", "history", "-table", "chat"}, {"-mode", "history", "-page-pause", "-1s"}} {
		if _, err := options(append([]string{"-all"}, args...), io.Discard); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestMigrationApproval(t *testing.T) {
	scope := []string{"-channel-app-id", "1", "-env", "prod", "-from", "2026-04-01T00:00:00+08:00", "-until", "2026-04-02T00:00:00+08:00", "-snapshot", "S", "-target", "T", "-state-dir", "unused"}
	for _, example := range []struct {
		args []string
		ok   bool
	}{
		{nil, false}, {[]string{"-mode", "preflight"}, true}, {[]string{"-mode", "history", "-approve-reverse"}, false}, {[]string{"-mode", "verify"}, false}, {[]string{"-mode", "reverse", "-manifest", "N"}, false}, {[]string{"-mode", "reverse", "-manifest", "N", "-approve-reverse"}, true},
	} {
		_, err := options(append(scope, example.args...), io.Discard)
		if (err == nil) != example.ok {
			t.Errorf("args %v: %v", example.args, err)
		}
	}
}
