package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"hitall.com/middle-platform/sdk-service/internal/model"
)

func TestLookupServerEventUsesRegionEnvironment(t *testing.T) {
	for _, env := range []string{"test","prod"} {
		c := &checkConnector{
			columns:[]string{"game_id","region_id","server_group_id","game_status","region_status","group_status","env","game_config","app_id","app_code","app_status","app_config","global_enabled","channel_enabled"},
			rows:[][]driver.Value{
				{int64(10),int64(20),int64(30),int64(1),int64(1),int64(1),env,`{"gameSecret":"game-secret"}`,int64(1),"app1",int64(1),`{"appSecret":"secret1","eventReportChannel":"wanxin"}`,int64(1),int64(1)},
				{int64(10),int64(20),int64(30),int64(1),int64(1),int64(1),env,`{"gameSecret":"game-secret"}`,int64(2),"app2",int64(1),`{"appSecret":"secret2","eventReportChannel":"wanxin"}`,int64(1),int64(0)},
			},
		}
		db := sql.OpenDB(c)
		got,err := New(db).LookupServerEvent(context.Background(),"game","region","group")
		db.Close()
		if err != nil || got.GameID != 10 || got.RegionID != 20 || got.ServerGroupID != 30 || got.Env != env || got.GameSecret != "game-secret" || len(got.Targets) != 2 || got.Targets[0].ChannelAppID != 1 || got.Targets[1].ChannelAppID != 2 || got.Targets[0].AppSecret != "secret1" || got.Targets[1].ChannelEnabled != 0 { t.Fatalf("unexpected route: %v %v",got,err) }
		for _, condition := range []string{"r.game_id=g.id","sg.game_id=g.id","sg.region_id=r.id","a.game_id=g.id","a.prod_server_group_id","a.test_server_group_id","ch.env=r.env_type"} {
			if !strings.Contains(c.query,condition) { t.Fatalf("missing SQL predicate %s",condition) }
		}
		if len(c.args) != 3 || c.args[0].Value != "region" || c.args[1].Value != "group" || c.args[2].Value != "game" { t.Fatalf("incorrect arguments: %v",c.args) }
	}
}

func TestLookupServerEventNoAppsAndInvalidHierarchy(t *testing.T) {
	c := &checkConnector{
		columns:[]string{"game_id","region_id","server_group_id","game_status","region_status","group_status","env","game_config","app_id","app_code","app_status","app_config","global_enabled","channel_enabled"},
		rows:[][]driver.Value{{int64(10),int64(20),int64(30),int64(1),int64(1),int64(1),"test",`{"gameSecret":"secret"}`,nil,nil,nil,nil,int64(1),int64(0)}},
	}
	db := sql.OpenDB(c)
	defer db.Close()
	s := New(db)
	got,err := s.LookupServerEvent(context.Background(),"game","region","group")
	if err != nil || len(got.Targets)!=0 { t.Fatalf("empty group: %v %v",got,err) }
	c.rows[0][5] = int64(0)
	if _,err := s.LookupServerEvent(context.Background(),"game","region","group"); !errors.Is(err,model.ErrDisabled) { t.Fatalf("disabled: %v",err) }
	c.rows = nil
	if _,err := s.LookupServerEvent(context.Background(),"game","region","group"); !errors.Is(err,model.ErrNotFound) { t.Fatalf("not found: %v",err) }
}
