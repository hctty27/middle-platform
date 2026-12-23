package sqlguard

import (
	"strings"
	"testing"
)

func TestScopedTableReferences(t *testing.T) {
	scope := Scope{GameID: 7, Database: "analytics"}
	for _, sql := range []string{
		`WITH v_roles AS (SELECT 1) SELECT * FROM v_roles`,
		`WITH a AS (SELECT 1) SELECT * FROM analytics.a`,
		`WITH a AS (SELECT * FROM a) SELECT * FROM a`,
		`WITH a AS (SELECT * FROM b), b AS (SELECT 1) SELECT * FROM a`,
		`SELECT * FROM (WITH a AS (SELECT 1) SELECT * FROM a) JOIN a USING id`,
		`SELECT * FROM (SELECT 1) AS src, v_orders`,
		`SELECT * FROM v_orders WHERE game_id IN v_roles`,
		`SELECT * FROM v_orders)`,
	} {
		if _, _, err := ValidateAndRewrite(sql, scope, 10); err == nil {
			t.Errorf("expected rejection: %s", sql)
		}
	}
	for _, sql := range []string{
		`WITH a AS (SELECT * FROM v_orders), b AS (SELECT * FROM a) SELECT * FROM b JOIN analytics.v_roles AS r USING role_id`,
		`SELECT * FROM (SELECT * FROM v_roles) r JOIN v_orders AS o ON r.role_id = o.role_id`,
		`SELECT * FROM v_roles WHERE role_id IN (SELECT role_id FROM analytics.v_orders)`,
	} {
		_, display, err := ValidateAndRewrite(sql, scope, 10)
		if err != nil || strings.Count(display, "WHERE game_id = 7") != 2 {
			t.Fatalf("%s: %s %v", sql, display, err)
		}
	}
}
