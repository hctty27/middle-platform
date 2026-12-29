package ch

import "testing"

func TestServerSortingKey(t *testing.T) {
	for table, suffix := range map[string]string{"dwd_server_open": "", "dwd_server_online": ", stat_time_5m"} {
		if !validServerKey(table, "game_id, env, region_id, server_group_id, server_id"+suffix) || validServerKey(table, "game_id, env, server_id"+suffix) {
			t.Fatalf("incorrect server key check for %s", table)
		}
	}
	if validServerKey("dwd_server_online", "game_id, env, region_id, server_group_id, server_id") {
		t.Fatal("time bucket required")
	}
}
