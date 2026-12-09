package api

import (
 "bytes"
 "database/sql"
 "encoding/json"
 "net/http"
 "net/http/httptest"
 "os"
 "strings"
 "testing"

 _ "github.com/go-sql-driver/mysql"
)

func TestEventCatalogAdminMySQL(t *testing.T){
 dsn:=os.Getenv("TEST_SDK_ADMIN_DB_DSN")
 if dsn==""{t.Skip("TEST_SDK_ADMIN_DB_DSN not configured")}
 db,err:=sql.Open("mysql",dsn);if err!=nil{t.Fatal(err)}
 defer db.Close()
 db.SetMaxOpenConns(1);db.SetMaxIdleConns(1)
 if _,err:=db.Exec("CREATE TABLE config_revision(id BIGINT PRIMARY KEY, revision BIGINT NOT NULL)");err!=nil{t.Fatal(err)}
 defer db.Exec("DROP TABLE config_revision")
 if _,err:=db.Exec("INSERT INTO config_revision VALUES(1,1)");err!=nil{t.Fatal(err)}
 raw,err:=os.ReadFile("../../../db/incremental/V0028__event_mapping_engine.sql");if err!=nil{t.Fatal(err)}
 for _,part:=range strings.Split(string(raw),";"){
  part=strings.TrimSpace(part);if part==""{continue}
  if _,err:=db.Exec(part);err!=nil{t.Fatal(err)}
  for _,table:=range []string{"sdk_event_definition","sdk_event_platform","sdk_platform_event_mapping"}{
   if strings.Contains(part,"CREATE TABLE "+table+" ("){defer db.Exec("DROP TABLE "+table)}
  }
 }
 raw,err=os.ReadFile("../../../db/incremental/V0030__standard_event_schema.sql");if err!=nil{t.Fatal(err)}
 for _,part:=range strings.Split(string(raw),";"){part=strings.TrimSpace(part);if part==""{continue};if _,err:=db.Exec(part);err!=nil{t.Fatal(err)}}
 raw,err=os.ReadFile("../../../db/incremental/V0032__event_default_archive.sql");if err!=nil{t.Fatal(err)}
 for _,part:=range strings.Split(string(raw),";"){part=strings.TrimSpace(part);if part==""{continue};if _,err:=db.Exec(part);err!=nil{t.Fatal(err)}}
 mux:=http.NewServeMux();registerEventAdminRoutes(mux,db)
 const path="/api/sdk/admin/event-catalog"
 request:=func(method,url string,input any)*httptest.ResponseRecorder{
  t.Helper()
  var body []byte
  if input!=nil{var err error;body,err=json.Marshal(input);if err!=nil{t.Fatal(err)}}
  rec:=httptest.NewRecorder();mux.ServeHTTP(rec,httptest.NewRequest(method,url,bytes.NewReader(body)));return rec
 }
 get:=func()eventAdminCatalog{
  t.Helper();rec:=request("GET",path,nil);if rec.Code!=200{t.Fatalf("GET %d %s",rec.Code,rec.Body)}
  var c eventAdminCatalog;if err:=json.Unmarshal(rec.Body.Bytes(),&c);err!=nil{t.Fatal(err)};return c
 }
 original:=get()
 if len(original.Definitions)!=7||len(original.Platforms)!=2||len(original.Mappings)!=8||len(original.Revision)!=64{t.Fatalf("invalid seeded catalog %+v",original)}
 for _,d:=range original.Definitions{want:=d.Scope=="game"&&(d.Code=="role_create"||d.Code=="role_login"||d.Code=="role_offline");if d.DefaultArchive==nil||*d.DefaultArchive!=want{t.Fatalf("unexpected default archive: %+v",d)}}
 enabled:=true
 candidate:=get()
 for i:=range candidate.Definitions{if candidate.Definitions[i].Code=="role_login"{v:=false;candidate.Definitions[i].DefaultArchive=&v}}
 for i:=range candidate.Definitions{d:=&candidate.Definitions[i];if d.ValidationMode!="schema"{t.Fatalf("not migrated: %s",d.Code)};if d.Code=="role_login"{var schema map[string]any;if err:=json.Unmarshal(d.Schema,&schema);err!=nil{t.Fatal(err)};schema["properties"].(map[string]any)["source"]=map[string]any{"type":"string"};d.Schema,_=json.Marshal(schema)}}
 candidate.Definitions=append(candidate.Definitions,eventAdminDefinition{Scope:"server",Code:"server_online",Name:"在线人数",Aliases:[]string{},ValidationMode:"schema",Schema:json.RawMessage(`{"type":"object","additionalProperties":false,"required":["count"],"properties":{"count":{"type":"integer","minimum":0}}}`),Enabled:&enabled})
 candidate.Mappings=append(candidate.Mappings,eventAdminMapping{Scope:"server",EventCode:"server_online",PlatformCode:"wanxin",PlatformEvent:"online_notice",Rules:json.RawMessage(`[{"from":"/ext/count","to":"/ext/count","required":true},{"from":"/event_time_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec"}]`),Enabled:&enabled})
 draftPreview:=map[string]any{"scope":"server","platformCode":"wanxin","body":json.RawMessage(`{"game_code":"g","region_code":"r","server_group_code":"sg","event":"server_online","event_time_ms":1000,"ext":{"count":0}}`),"catalog":candidate}
 rec:=request("POST",path+"/preview",draftPreview);if rec.Code!=200||!strings.Contains(rec.Body.String(),`"body":{"event":"online_notice","ext":{"count":0,"timestamp":1}}`){t.Fatalf("draft preview %d %s",rec.Code,rec.Body)}
 if get().Revision!=original.Revision{t.Fatal("draft preview published configuration")}
 rec=request("PUT",path,candidate);if rec.Code!=200{t.Fatalf("publish %d: %s",rec.Code,rec.Body)}
 current:=get();for _,d:=range current.Definitions{if d.Code=="role_login"&&(d.DefaultArchive==nil||*d.DefaultArchive){t.Fatal("default archive not persisted")}};if current.Revision==original.Revision||len(current.Definitions)!=8||len(current.Mappings)!=9{t.Fatal("publish not visible")}
 for _,d:=range current.Definitions{if d.Code=="role_login"&&!strings.Contains(string(d.Schema),`"source"`){t.Fatal("standard schema edit missing")}}
 rec=request("PUT",path,candidate);if rec.Code!=409{t.Fatalf("stale update %d %s",rec.Code,rec.Body)}
 preview:=map[string]any{"scope":"server","platformCode":"wanxin","body":json.RawMessage(`{"game_code":"g","region_code":"r","server_group_code":"sg","event":"server_online","event_time_ms":1793700000123,"ext":{"count":0}}`)}
 rec=request("POST",path+"/preview",preview)
 if rec.Code!=200||!strings.Contains(rec.Body.String(),`"body":{"event":"online_notice","ext":{"count":0,"timestamp":1793700000}}`)||!strings.Contains(rec.Body.String(),`"sent":false`){t.Fatalf("preview %d: %s",rec.Code,rec.Body)}
 if get().Revision!=current.Revision{t.Fatal("preview wrote configuration")}
 invalid:=get()
 invalid.Mappings[0].Rules=json.RawMessage(`[{"from":"/ext/x","to":"/ext/x","transform":"execute"}]`)
 rec=request("PUT",path,invalid);if rec.Code!=400{t.Fatalf("invalid publish %d %s",rec.Code,rec.Body)}
 if get().Revision!=current.Revision{t.Fatal("invalid publish changed catalog")}
 original.Revision=current.Revision
 rec=request("PUT",path,original);if rec.Code!=200{t.Fatalf("remove added event %d %s",rec.Code,rec.Body)}
 if got:=get();len(got.Definitions)!=7||len(got.Mappings)!=8{t.Fatalf("delete not applied: %+v",got)}
 rec=request("POST",path+"/preview",preview);if rec.Code!=400{t.Fatalf("deleted event preview %d",rec.Code)}
}
