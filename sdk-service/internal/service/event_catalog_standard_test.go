package service

import (
 "os"
 "regexp"
 "testing"
)

func standardMigrationDefinition(t *testing.T, scope,event string) *eventDefinition {
 t.Helper()
 raw,err:=os.ReadFile("../../../db/config_center/archive/V0030__standard_event_schema.sql");if err!=nil{t.Fatal(err)}
 r:=regexp.MustCompile("(?s)UPDATE sdk_event_definition SET validation_mode='schema',ext_schema=CAST\\('([^']+)' AS JSON\\)\\s+WHERE validation_mode<>'schema' AND event_scope='"+regexp.QuoteMeta(scope)+"' AND event_code='"+regexp.QuoteMeta(event)+"'")
 match:=r.FindSubmatch(raw);if len(match)!=2{t.Fatalf("missing schema %s/%s",scope,event)}
 var schema eventSchema
 if err:=strictEventJSON(match[1],&schema);err!=nil{t.Fatal(err)}
 if err:=schema.compile(0);err!=nil{t.Fatal(err)}
 return &eventDefinition{mode:"schema",enabled:true,schema:&schema,mappings:map[string]*eventMapping{}}
}
func standardMigrationMapping(t *testing.T,scope,event,platform,name string)*eventMapping{
 t.Helper()
 raw,err:=os.ReadFile("../../../db/config_center/archive/V0030__standard_event_schema.sql");if err!=nil{t.Fatal(err)}
 r:=regexp.MustCompile("(?s)SET m.mapping_config=CAST\\('([^']+)' AS JSON\\),m.version=m.version\\+1\\s+WHERE d.validation_mode<>'schema' AND d.event_scope='"+regexp.QuoteMeta(scope)+"' AND d.event_code='"+regexp.QuoteMeta(event)+"' AND p.code='"+regexp.QuoteMeta(platform)+"'")
 match:=r.FindSubmatch(raw);if len(match)!=2{t.Fatalf("missing mapping %s/%s/%s",scope,event,platform)}
 m,err:=compileEventMapping(name,match[1]);if err!=nil{t.Fatal(err)}
 return m
}
func TestStandardSchemaCanAddField(t *testing.T){
 d:=standardMigrationDefinition(t,"game","role_login")
 d.mappings["fangzhou"]=standardMigrationMapping(t,"game","role_login","fangzhou","login")
 s:=&eventSnapshot{definitions:map[string]*eventDefinition{"game/role_login":d}}
 raw:=[]byte(`{"event":"role_login","event_time_ms":1000,"ext":{"role":`+roleIdentity+`,"source":"new"}}`)
 if _,err:=s.game(raw,"fangzhou");err==nil{t.Fatal("accepted undeclared field")}
 d.schema.Properties["source"]=&eventSchema{Type:"string"}
 if _,err:=s.game(raw,"fangzhou");err!=nil{t.Fatal(err)}
}
func TestStandardSchemaRejectsInvalidRequests(t *testing.T){
 for _,tc:=range []struct{event,ext string}{
  {"role_login",`{"role":`+roleIdentity+`,"login_at_ms":1}`},
  {"role_login",`{"role":{"open_id":"　","role_id":"r","role_name":"r","original_server_id":"s","original_server_name":"s"}}`},
  {"role_active",`{"role":`+roleIdentity+`,"active_value":"1"}`},
  {"role_create_effective",`{"role":`+roleIdentity+`,"effective_value":null}`},
  {"role_offline",`{"role":`+roleIdentity+`,"login_at_ms":1001}`},
 }{
  d:=standardMigrationDefinition(t,"game",tc.event)
  s:=&eventSnapshot{definitions:map[string]*eventDefinition{"game/"+tc.event:d}}
  raw:=[]byte(`{"event":"`+tc.event+`","event_time_ms":1000,"ext":`+tc.ext+`}`)
  data,err:=eventObject(raw);if err!=nil{t.Fatal(err)}
  if _,err=s.definitions["game/"+tc.event].prepareGame(raw,data);err==nil{t.Fatalf("accepted %s",raw)}
 }
}
