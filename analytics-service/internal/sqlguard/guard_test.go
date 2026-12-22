package sqlguard

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateAndRewriteAllowedQueries(t *testing.T) {
	scope := Scope{Database: "sdk_ops_analytics", GameID: 42, AllowedGameIDs: []int64{42, 99}}

	t.Run("simple view without alias", func(t *testing.T) {
		execSQL, dispSQL, err := ValidateAndRewrite("SELECT paid_date, sum(paid_amount_yuan) FROM v_orders GROUP BY paid_date ORDER BY paid_date DESC;", scope, 500)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantInject := "(SELECT * FROM sdk_ops_analytics.v_orders WHERE game_id = 42) AS v_orders"
		if !strings.Contains(dispSQL, wantInject) {
			t.Fatalf("missing forced game_id rewrite in %s", dispSQL)
		}
		if !strings.HasSuffix(dispSQL, "LIMIT 500") || !strings.HasSuffix(execSQL, "LIMIT 501") {
			t.Fatalf("unexpected limit wrap: disp=%s exec=%s", dispSQL, execSQL)
		}
	})

	t.Run("CTE with join and explicit alias", func(t *testing.T) {
		sql := `
		WITH paid AS (
			SELECT role_id, sum(paid_amount_yuan) AS amt
			FROM sdk_ops_analytics.v_orders o
			WHERE o.paid_date >= '2026-12-01'
			GROUP BY role_id
		)
		SELECT r.role_name, p.amt
		FROM paid p
		LEFT JOIN v_roles AS r ON p.role_id = r.role_id
		UNION ALL
		SELECT 'total', sum(amt) FROM paid`
		_, dispSQL, err := ValidateAndRewrite(sql, scope, 200)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(dispSQL, "(SELECT * FROM sdk_ops_analytics.v_orders WHERE game_id = 42) AS o") {
			t.Fatalf("missing v_orders rewrite: %s", dispSQL)
		}
		if !strings.Contains(dispSQL, "(SELECT * FROM sdk_ops_analytics.v_roles WHERE game_id = 42) AS r") {
			t.Fatalf("missing v_roles rewrite: %s", dispSQL)
		}
		if !strings.HasSuffix(dispSQL, "LIMIT 200") {
			t.Fatalf("unexpected limit: %s", dispSQL)
		}
	})

	t.Run("comment stripped safely", func(t *testing.T) {
		sql := "-- 注释中的 DROP TABLE 不应误杀\nSELECT count() FROM v_daily_activity /* ; DELETE FROM x */"
		_, dispSQL, err := ValidateAndRewrite(sql, scope, 100)
		if err != nil {
			t.Fatalf("comment should not trigger rejection: %v", err)
		}
		if !strings.Contains(dispSQL, "WHERE game_id = 42) AS v_daily_activity") {
			t.Fatalf("missing rewrite: %s", dispSQL)
		}
	})
}

func TestValidateAndRewriteRejectsUnsafeQueries(t *testing.T) {
	scope := Scope{Database: "sdk_ops_analytics", GameID: 42, AllowedGameIDs: []int64{42}}
	cases := []struct {
		name string
		sql  string
	}{
		{"empty", "   "},
		{"multi statement", "SELECT * FROM v_orders; DROP TABLE v_orders"},
		{"drop keyword", "DROP TABLE v_orders"},
		{"show tables", "SHOW TABLES"},
		{"system table", "SELECT * FROM system.tables"},
		{"raw physical table", "SELECT * FROM dwd_game_order"},
		{"other database", "SELECT * FROM mysql_db.v_orders"},
		{"url table function", "SELECT * FROM url('http://example.com', 'CSV')"},
		{"remote function", "SELECT * FROM remote('127.0.0.1', 'default', 't')"},
		{"into outfile", "SELECT * FROM v_orders INTO OUTFILE '/tmp/a.csv'"},
		{"settings clause", "SELECT * FROM v_orders SETTINGS max_threads = 1"},
		{"unknown view", "SELECT * FROM v_secret_table"},
		{"unclosed comment", "SELECT * FROM v_orders /* unclosed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ValidateAndRewrite(tc.sql, scope, 500)
			if !errors.Is(err, ErrSQLRejected) {
				t.Fatalf("expected ErrSQLRejected for %s, got %v", tc.sql, err)
			}
		})
	}

	t.Run("unauthorized game_id", func(t *testing.T) {
		badScope := Scope{Database: "sdk_ops_analytics", GameID: 999, AllowedGameIDs: []int64{42}}
		_, _, err := ValidateAndRewrite("SELECT * FROM v_orders", badScope, 500)
		if !errors.Is(err, ErrSQLRejected) {
			t.Fatalf("expected unauthorized rejection, got %v", err)
		}
	})
}
