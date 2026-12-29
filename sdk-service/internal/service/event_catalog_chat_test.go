package service

import (
 "bytes"
 "errors"
 "os"
 "regexp"
 "strings"
 "testing"
 "hitall.com/middle-platform/sdk-service/internal/model"
)

func TestCatalogChatSeedParity(t *testing.T){
 raw,err:=os.ReadFile("../../../db/config_center/archive/V0028__event_mapping_engine.sql")
 if err!=nil{t.Fatal(err)}
 re:=regexp.MustCompile(`(?s)SELECT p\.id,d\.id,'chat','([^']+)'\s+FROM sdk_event_platform p JOIN sdk_event_definition d ON d\.event_scope='game' AND d\.event_code='role_chat'\s+WHERE p\.code='([^']+)'`)
 matches:=re.FindAllSubmatch(raw,-1)
 if len(matches)!=2{t.Fatalf("got %d chat mappings",len(matches))}
 def:=&eventDefinition{mode:"legacy_chat",enabled:true,mappings:map[string]*eventMapping{}}
 for _,match:=range matches{
  m,err:=compileEventMapping("chat",match[1]);if err!=nil{t.Fatal(err)}
  def.mappings[string(match[2])]=m
 }
 s:=&eventSnapshot{definitions:map[string]*eventDefinition{"game/role_chat":def}}
 migrated:=standardMigrationDefinition(t,"game","role_chat")
 for _,channel:=range []string{"fangzhou","wanxin"}{migrated.mappings[channel]=standardMigrationMapping(t,"game","role_chat",channel,"chat")}
 current:=&eventSnapshot{definitions:map[string]*eventDefinition{"game/role_chat":migrated}}
 for _,tc:=range []struct{kind,extra string}{
  {"local",""},{"cross_server",""},{"private",`"recipient":`+recipient},{"family",`"family":{"id":"f","name":"family"}`},
 }{
  for _,money:=range []string{"","0","5","105","150","9223372036854775807"}{
   body:=chatBody(tc.kind,tc.extra)
   if money!=""{body=[]byte(strings.Replace(string(body),`"role_level":10`,`"role_level":10,"recharge_total_cent":`+money,1))}
   for _,channel:=range []string{"fangzhou","wanxin"}{
    want,werr:=adaptChatEvent(body,channel)
    standard:=standardizeLegacyTestBody(body)
    got,err:=s.game(standard,channel)
    next,nextErr:=current.game(standard,channel)
    if !errors.Is(nextErr,err)||!bytes.Equal(next,got){t.Fatalf("V0030 %s/%s: got %s want %s err %v want %v",channel,tc.kind,next,got,nextErr,err)}
    if werr!=nil{if !errors.Is(err,werr){t.Fatalf("%s: %v want %v",channel,err,werr)};continue}
    if err!=nil || !bytes.Equal(got,want){t.Fatalf("%s/%s got %s want %s err %v",channel,tc.kind,got,want,err)}
   }
  }
 }
 for _,body:=range [][]byte{chatBody("private",""),chatBody("local",`"recipient":`+recipient),chatBody("family",""),chatBody("unknown","")}{
  if _,err:=current.game(standardizeLegacyTestBody(body),"fangzhou");!errors.Is(err,model.ErrInvalidChat){t.Fatalf("V0030 accepted invalid %s: %v",body,err)}
  if _,err:=s.game(standardizeLegacyTestBody(body),"fangzhou");!errors.Is(err,model.ErrInvalidChat){t.Fatalf("accepted invalid %s: %v",body,err)}
 }
 def.mappings["fangzhou"].enabled=false
 if _,err:=s.game(standardizeLegacyTestBody(chatBody("local","")),"fangzhou");!errors.Is(err,model.ErrInvalidConfig){t.Fatal("disabled chat mapping accepted")}
 delete(s.definitions,"game/role_chat")
 if _,err:=s.game(standardizeLegacyTestBody(chatBody("local","")),"fangzhou");!errors.Is(err,model.ErrUnsupportedGameEvent){t.Fatal("deleted chat mapping fell back")}
}

func TestEventConditionalSchema(t *testing.T){
 var schema eventSchema
 raw:=[]byte(`{"type":"object","additionalProperties":false,"required":["kind"],"properties":{"kind":{"type":"string","enum":["private","local"]},"recipient":{"type":"string"}},"x-conditions":[{"when":{"path":"/kind","equals":"private"},"required":["recipient"]},{"when":{"path":"/kind","equals":"local"},"forbidden":["recipient"]}]}`)
 if err:=strictEventJSON(raw,&schema);err!=nil{t.Fatal(err)}
 if err:=schema.compile(0);err!=nil{t.Fatal(err)}
 for _,tc:=range []struct{raw string;valid bool}{
  {`{"kind":"private","recipient":"r"}`,true},{`{"kind":"local"}`,true},
  {`{"kind":"private"}`,false},{`{"kind":"local","recipient":"r"}`,false},{`{"kind":"other"}`,false},
 }{
  data,err:=eventObject([]byte(tc.raw));if err!=nil{t.Fatal(err)}
  if schema.valid(data)!=tc.valid{t.Fatalf("wrong result %s",tc.raw)}
 }
}
