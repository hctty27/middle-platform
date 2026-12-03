package service

import (
 "bytes"
 "encoding/json"
 "testing"
)

func TestEventSchemaAnnotations(t *testing.T) {
 valid := `{"type":"object","title":"在线人数参数","description":"上报当前区服在线人数","examples":[{"count":12}],"additionalProperties":false,"properties":{"count":{"type":"integer","title":"在线人数","description":"当前在线角色数量","examples":[0,12],"minimum":0}},"required":["count"]}`
 var schema eventSchema
 if err:=strictEventJSON([]byte(valid),&schema);err!=nil{t.Fatal(err)}
 if err:=schema.compile(0);err!=nil{t.Fatalf("valid annotations rejected: %v",err)}
 if schema.Title!="在线人数参数" || schema.Description!="上报当前区服在线人数" || len(schema.Examples)==0 || schema.Properties["count"].Title!="在线人数" || len(schema.Properties["count"].Examples)==0 {
  t.Fatalf("annotations not decoded: %+v",schema)
 }
 for _,raw:=range []string{
  `{"type":"object","title":1,"additionalProperties":false,"properties":{}}`,
  `{"type":"object","description":false,"additionalProperties":false,"properties":{}}`,
  `{"type":"object","examples":null,"additionalProperties":false,"properties":{}}`,
  `{"type":"object","examples":{"count":1},"additionalProperties":false,"properties":{}}`,
  `{"type":"object","examples":[{"x":1,"x":2}],"additionalProperties":false,"properties":{}}`,
 }{
  var invalid eventSchema
  if err:=strictEventJSON([]byte(raw),&invalid);err==nil && invalid.compile(0)==nil{t.Fatalf("accepted invalid annotation: %s",raw)}
 }
}
func TestEventSchemaConditionsRequireScalarDiscriminator(t *testing.T) {
 for _,raw:=range []string{
  `{"type":"object","additionalProperties":false,"properties":{"nested":{"type":"object","additionalProperties":false,"properties":{}}},"x-conditions":[{"when":{"path":"/nested","equals":"x"}}]}`,
  `{"type":"object","additionalProperties":false,"properties":{"kind":{"type":"string"}},"x-conditions":[{"when":{"path":"/missing","equals":"x"}}]}`,
 }{
  var schema eventSchema
  if err:=strictEventJSON([]byte(raw),&schema);err!=nil{t.Fatal(err)}
  if err:=schema.compile(0);err==nil{t.Fatalf("accepted invalid condition schema: %s",raw)}
 }
}
func TestConfiguredFieldMapping(t *testing.T) {
 m,err:=compileEventMapping("role_login",[]byte(`[{"from":"/ext/value","to":"/ext/activeValue","transform":"int64_to_string","required":true},{"from":"/ext/time","to":"/ext/timestamp","transform":"unix_ms_to_sec"},{"from":"/ext/default","to":"/ext/effectiveValue","default":1}]`))
 if err!=nil{t.Fatal(err)}
 for _,tc:=range []struct{raw,want string}{
  {`{"ext":{"value":9223372036854775807,"time":1793700000123}}`,`{"event":"role_login","ext":{"activeValue":"9223372036854775807","effectiveValue":1,"timestamp":1793700000}}`},
  {`{"ext":{"value":"0","time":1000,"default":0}}`,`{"event":"role_login","ext":{"activeValue":"0","effectiveValue":0,"timestamp":1}}`},
 }{
  data,err:=eventObject([]byte(tc.raw));if err!=nil{t.Fatal(err)}
  got,err:=m.apply(data);if err!=nil||!bytes.Equal(got,[]byte(tc.want)){t.Fatalf("got %s: %v",got,err)}
 }
 for _,raw:=range []string{`{"ext":{"value":null}}`,`{"ext":{"value":9223372036854775808}}`,`{"ext":{}}`}{
  data,err:=eventObject([]byte(raw));if err!=nil{t.Fatal(err)}
  if _,err:=m.apply(data);err==nil{t.Fatalf("accepted %s",raw)}
 }
}
func TestConfiguredMappingRejectsInvalidRules(t *testing.T){
 for _,raw:=range []string{
  `[{"from":"/ext/a","to":"/ext/a","transform":"exec"}]`,
  `[{"from":"/ext/a","to":"/event"}]`,
  `[{"from":"/ext/a","to":"/ext/a"},{"from":"/ext/b","to":"/ext/a/b"}]`,
  `[{"from":"/ext/~2","to":"/ext/a"}]`,
 }{if _,err:=compileEventMapping("x",[]byte(raw));err==nil{t.Fatalf("accepted %s",raw)}}
}
func TestNewEventSchema(t *testing.T){
 var schema eventSchema
 if err:=strictEventJSON([]byte(`{"type":"object","required":["online"],"additionalProperties":false,"properties":{"online":{"type":"integer","minimum":0}}}`),&schema);err!=nil||schema.compile(0)!=nil{t.Fatalf("invalid schema: %v",err)}
 m,err:=compileEventMapping("online_notice",[]byte(`[{"from":"/ext/online","to":"/ext/count","required":true},{"from":"/event_time_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec"}]`))
 if err!=nil{t.Fatal(err)}
 s:=&eventSnapshot{definitions:map[string]*eventDefinition{"game/online":{mode:"schema",enabled:true,schema:&schema,mappings:map[string]*eventMapping{"fangzhou":m}}}}
 for _,raw:=range []string{`{"event":"online","event_time_ms":1000,"ext":{"online":0}}`,`{"event":"online","event_time_ms":1000,"ext":{"online":9223372036854775807}}`}{
  if _,err:=s.game([]byte(raw),"fangzhou");err!=nil{t.Fatal(err)}
 }
 for _,raw:=range []string{`{"event":"online","event_time_ms":1000,"ext":{"online":-1}}`,`{"event":"online","event_time_ms":1000,"ext":{"online":1,"other":1}}`,`{"event":"online","event_time_ms":1000,"ext":{"online":null}}`}{
  if _,err:=s.game([]byte(raw),"fangzhou");err==nil{t.Fatalf("accepted %s",raw)}
 }
 m.enabled=false
 if _,err:=s.game([]byte(`{"event":"online","event_time_ms":1000,"ext":{"online":0}}`),"fangzhou");err==nil{t.Fatal("disabled mapping forwarded")}
}
func TestSeedMappingsParity(t *testing.T){
 var fixtures []struct{Event,Channel,Name string;Fields json.RawMessage;Inputs []string}
 if err:=json.Unmarshal([]byte(seedMappingFixtures),&fixtures);err!=nil{t.Fatal(err)}
 for _,tc:=range fixtures{
  m,err:=compileEventMapping(tc.Name,tc.Fields);if err!=nil{t.Fatal(tc.Event,err)}
  d:=&eventDefinition{mode:"legacy_role",enabled:true,mappings:map[string]*eventMapping{tc.Channel:m}}
  canonical:=map[string]string{"login":"role_login","offline":"role_offline","efficient_create_role":"role_create_effective"}[tc.Event]
  if canonical==""{canonical=tc.Event}
  s:=&eventSnapshot{definitions:map[string]*eventDefinition{"game/"+canonical:d}}
  migrated:=standardMigrationDefinition(t,"game",canonical)
  migrated.mappings[tc.Channel]=standardMigrationMapping(t,"game",canonical,tc.Channel,tc.Name)
  current:=&eventSnapshot{definitions:map[string]*eventDefinition{"game/"+canonical:migrated}}
  for _,raw:=range tc.Inputs{
   standard:=standardizeLegacyTestBody([]byte(raw))
   want,err:=adaptReportedEvent(standard,tc.Channel);if err!=nil{t.Fatal(tc.Event,err)}
   got,err:=s.game(standard,tc.Channel)
   next,nextErr:=current.game(standard,tc.Channel)
   if nextErr!=nil||!bytes.Equal(next,got){t.Fatalf("V0030 %s: got %s want %s err %v",tc.Event,next,got,nextErr)}
   var a,b any
   if err!=nil || json.Unmarshal(got,&a)!=nil||json.Unmarshal(want,&b)!=nil{t.Fatalf("%s got %s err %v",tc.Event,got,err)}
   aa,_:=json.Marshal(a);bb,_:=json.Marshal(b)
   if !bytes.Equal(aa,bb){t.Fatalf("%s got %s want %s",tc.Event,got,want)}
  }
 }
}

const seedMappingFixtures = `[{"Event":"login","Channel":"fangzhou","Name":"login","Fields":[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/ext/login_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade"},{"from":"/ext/role/reincarnation_level","to":"/ext/roleTurnup"},{"from":"/ext/role/recharge_total_cent","to":"/ext/money"},{"from":"/ext/role/ip","to":"/ext/loginIp","omitEmpty":true},{"from":"/ext/family/id","to":"/ext/familyId"},{"from":"/ext/family/name","to":"/ext/familyName"},{"from":"/ext/login_at_ms","to":"/ext/loginTime","required":true},{"from":"/ext/offline_at_ms","to":"/ext/offlineTime","default":0}],"Inputs":["{\"event\":\"login\",\"ext\":{\"role\":{\"open_id\":\"u1\",\"role_id\":\"r1\",\"role_name\":\"角色\",\"original_server_id\":\"s1\",\"original_server_name\":\"一区\",\"role_level\":1,\"vip_level\":0,\"recharge_total_cent\":123400,\"reincarnation_level\":0,\"profession_id\":\"p1\",\"profession_name\":\"战士\",\"ip\":\"192.0.2.1\"},\"login_at_ms\":1793700000123,\"family\":{\"id\":\"f\",\"name\":\"家族\"}}}"]},{"Event":"role_create","Channel":"fangzhou","Name":"role_create","Fields":[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/ext/created_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/created_at_ms","to":"/ext/createTime","required":true},{"from":"/ext/os","to":"/ext/os","omitEmpty":true},{"from":"/ext/device_brand","to":"/ext/brand","omitEmpty":true},{"from":"/ext/role/ip","to":"/ext/ip","omitEmpty":true}],"Inputs":["{\"event\":\"role_create\",\"ext\":{\"role\":{\"open_id\":\"u1\",\"role_id\":\"r1\",\"role_name\":\"角色\",\"original_server_id\":\"s1\",\"original_server_name\":\"一区\",\"role_level\":1,\"vip_level\":0,\"recharge_total_cent\":123400,\"reincarnation_level\":0,\"profession_id\":\"p1\",\"profession_name\":\"战士\",\"ip\":\"192.0.2.1\"},\"created_at_ms\":1793700000123,\"os\":\"ios\",\"device_brand\":\"phone\"}}"]},{"Event":"offline","Channel":"fangzhou","Name":"offline","Fields":[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/ext/offline_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade"},{"from":"/ext/role/reincarnation_level","to":"/ext/roleTurnup"},{"from":"/ext/role/recharge_total_cent","to":"/ext/money"},{"from":"/ext/role/ip","to":"/ext/loginIp","omitEmpty":true},{"from":"/ext/family/id","to":"/ext/familyId"},{"from":"/ext/family/name","to":"/ext/familyName"},{"from":"/ext/login_at_ms","to":"/ext/loginTime","required":true},{"from":"/ext/offline_at_ms","to":"/ext/offlineTime","default":0}],"Inputs":["{\"event\":\"offline\",\"ext\":{\"role\":{\"open_id\":\"u1\",\"role_id\":\"r1\",\"role_name\":\"角色\",\"original_server_id\":\"s1\",\"original_server_name\":\"一区\",\"role_level\":1,\"vip_level\":0,\"recharge_total_cent\":123400,\"reincarnation_level\":0,\"profession_id\":\"p1\",\"profession_name\":\"战士\",\"ip\":\"192.0.2.1\"},\"login_at_ms\":1793700000123,\"offline_at_ms\":1793700001123}}"]},{"Event":"efficient_create_role","Channel":"fangzhou","Name":"role_create_effective","Fields":[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/ext/effective_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade"},{"from":"/ext/effective_value","to":"/ext/effectiveValue","default":1}],"Inputs":["{\"event\":\"efficient_create_role\",\"ext\":{\"role\":{\"open_id\":\"u1\",\"role_id\":\"r1\",\"role_name\":\"角色\",\"original_server_id\":\"s1\",\"original_server_name\":\"一区\",\"role_level\":1,\"vip_level\":0,\"recharge_total_cent\":123400,\"reincarnation_level\":0,\"profession_id\":\"p1\",\"profession_name\":\"战士\",\"ip\":\"192.0.2.1\"},\"effective_at_ms\":1793700000123}}"]},{"Event":"role_active","Channel":"fangzhou","Name":"role_login","Fields":[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel","transform":"int64_to_string"},{"from":"/ext/active_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade","transform":"int64_to_string"},{"from":"/ext/active_value","to":"/ext/activeValue","transform":"int64_to_string","required":true},{"from":"/ext/family/id","to":"/ext/familyId"},{"from":"/ext/family/name","to":"/ext/familyName"}],"Inputs":["{\"event\":\"role_active\",\"ext\":{\"role\":{\"open_id\":\"u1\",\"role_id\":\"r1\",\"role_name\":\"角色\",\"original_server_id\":\"s1\",\"original_server_name\":\"一区\",\"role_level\":1,\"vip_level\":0,\"recharge_total_cent\":123400,\"reincarnation_level\":0,\"profession_id\":\"p1\",\"profession_name\":\"战士\",\"ip\":\"192.0.2.1\"},\"active_at_ms\":1793700000123,\"active_value\":\"0\",\"family\":{\"id\":\"f\",\"name\":\"家族\"}}}"]}]`

func TestUnregisteredGameEventAlwaysRejected(t *testing.T) {
	s := &eventSnapshot{definitions: map[string]*eventDefinition{}}
	raw := []byte(`{"event":"old_custom","event_time_ms":1,"ext":{"x":1}}`)
	for _, channel := range []string{"fangzhou", "wanxin", "new_platform", "unknown", ""} {
		if got, err := s.game(raw, channel); err == nil || got != nil {
			t.Fatalf("unregistered event forwarded to %q: %s", channel, got)
		}
	}
}
