package charchive

import (
	"strings"
	"testing"
)

func TestNativeDSN(t *testing.T) {
	for _, dsn := range []string{"", "http://user:secret@localhost/db", "clickhouse://user:secret@localhost:9000", "clickhouse://user:secret@localhost/db?debug=true", "clickhouse://user:secret@localhost/db?secure=true&skip_verify=true"} {
		db, err := OpenClickHouse(dsn)
		if db != nil {
			db.Close()
		}
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("unsafe DSN accepted or credential disclosed")
		}
	}
	db, err := OpenClickHouse("clickhouse://localhost:9000/sdk_analytics")
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
}
