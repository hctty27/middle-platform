package service

import (
 "encoding/json"
 "os"
 "regexp"
 "testing"

 "hitall.com/middle-platform/sdk-service/internal/model"
)

func TestServerOnlineSeed(t *testing.T) {
 raw, err := os.ReadFile("../../../db/config_center/archive/V0034__server_online_event.sql")
 if err != nil { t.Fatal(err) }
 schemaMatch := regexp.MustCompile("'server_online','在线','\\[\\]','schema','([^']+)'").FindSubmatch(raw)
 mappingMatch := regexp.MustCompile("SELECT p\\.id,d\\.id,'online','([^']+)'").FindSubmatch(raw)
 if len(schemaMatch) != 2 || len(mappingMatch) != 2 { t.Fatal("missing server_online SQL seed") }
 var schema eventSchema
 if err := strictEventJSON(schemaMatch[1], &schema); err != nil { t.Fatal(err) }
 if err := schema.compile(0); err != nil { t.Fatal(err) }
 mapping, err := compileEventMapping("online", mappingMatch[1])
 if err != nil { t.Fatal(err) }
 d := &eventDefinition{mode:"schema", enabled:true, schema:&schema, mappings:map[string]*eventMapping{"fangzhou":mapping}}
 snapshot := &eventSnapshot{definitions:map[string]*eventDefinition{"server/server_online":d}}
 for _, tc := range []struct{ext, want string}{
  {`{"server_id":"1","server_name":"一区","online_count":128}`, `{"event":"online","ext":{"areaId":"1","areaName":"一区","onlineCount":128,"timestamp":1793700000}}`},
  {`{"server_id":"1","server_name":"一区","online_count":0,"ios_online_count":0,"android_online_count":2,"pc_online_count":3,"h5_online_count":4,"other_online_count":5}`, `{"event":"online","ext":{"androidOnlineCount":2,"areaId":"1","areaName":"一区","h5OnlineCount":4,"iosOnlineCount":0,"onlineCount":0,"otherOnlineCount":5,"pcOnlineCount":3,"timestamp":1793700000}}`},
  {`{"server_id":"1","server_name":"一区"}`, ""},
  {`{"server_id":"1","server_name":"一区","online_count":-1}`, ""},
  {`{"server_id":"1","server_name":"一区","online_count":1,"ios_online_count":null}`, ""},
  {`{"server_id":"1","server_name":"一区","online_count":1,"pc_online_count":-1}`, ""},
  {`{"server_id":"1","server_name":"一区","online_count":1,"profession_id":"1"}`, ""},
 } {
  body := []byte(`{"game_code":"g","region_code":"r","server_group_code":"sg","event":"server_online","event_time_ms":1793700000123,"ext":`+tc.ext+"}")
  var input model.ServerEventRequest
  if err := json.Unmarshal(body,&input); err != nil { t.Fatal(err) }
  def, data, err := snapshot.server(input,body)
  if tc.want == "" { if err == nil { t.Fatalf("accepted invalid ext: %s",tc.ext) }; continue }
  if err != nil { t.Fatal(err) }
  got, err := def.mappings["fangzhou"].apply(data)
  if err != nil || string(got) != tc.want { t.Fatalf("got %s want %s err %v",got,tc.want,err) }
 }
}
