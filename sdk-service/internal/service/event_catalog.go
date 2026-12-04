package service

import (
 "bytes"
 "context"
 "database/sql"
 "encoding/json"
 "errors"
 "fmt"
 "io"
 "strconv"
 "strings"
 "sync"
 "time"
 "unicode/utf8"

 "hitall.com/middle-platform/sdk-service/internal/model"
)

// EventCatalog reads an immutable catalog in a single SQL statement. No event
// payloads are stored. Refresh failure never falls back to a disabled mapping.
type EventCatalog struct {
 db *sql.DB
 ttl time.Duration
 mu sync.RWMutex
 current *eventSnapshot
 expires time.Time
 flight *eventCatalogFlight
 // Optional loader for deterministic concurrency tests; production uses SQL.
 load func(context.Context)(*eventSnapshot,error)
}
type eventCatalogFlight struct { done chan struct{}; result *eventSnapshot; err error }
type eventSnapshot struct { definitions map[string]*eventDefinition }
type eventDefinition struct {
 mode string
 enabled bool
 schema *eventSchema
 mappings map[string]*eventMapping
}
type eventMapping struct {
 event string
 enabled bool
 fields []eventField
}
type eventField struct {
 From string `json:"from"`
 To string `json:"to"`
 Transform string `json:"transform,omitempty"`
 Default json.RawMessage `json:"default,omitempty"`
 Required bool `json:"required,omitempty"`
 OmitEmpty bool `json:"omitEmpty,omitempty"`
 Values map[string]json.RawMessage `json:"values,omitempty"`
 When *eventCondition `json:"when,omitempty"`
 enumValues map[string]any
 src, dst []string
 fallback any
}

// eventCondition is a scalar equality predicate, not executable code.
type eventCondition struct {
 Path string `json:"path"`
 Equals json.RawMessage `json:"equals"`
 path []string
 value any
}
func (c *eventCondition) compile() error {
 var err error
 c.path,err=pointerParts(c.Path)
 if err!=nil || strictEventJSON(c.Equals,&c.value)!=nil {return model.ErrInvalidConfig}
 switch c.value.(type){case string,bool,json.Number:return nil}
 return model.ErrInvalidConfig
}
func (c *eventCondition) matches(data map[string]any) bool {
 v,ok:=getEventValue(data,c.path)
 if !ok{return false}
 switch v.(type){case string,bool,json.Number:return v==c.value}
 return false
}
// Supported, deliberately bounded JSON Schema subset. Unsupported keywords
// are rejected at configuration load, rather than silently ignored.
type eventSchema struct {
 Type string `json:"type"`
 Title string `json:"title,omitempty"`
 Description string `json:"description,omitempty"`
 Examples json.RawMessage `json:"examples,omitempty"`
 NonBlank bool `json:"x-non-blank,omitempty"`
 Trimmed bool `json:"x-trimmed,omitempty"`
 MaxEventTime bool `json:"x-max-event-time,omitempty"`
 Properties map[string]*eventSchema `json:"properties,omitempty"`
 Required []string `json:"required,omitempty"`
 AdditionalProperties *bool `json:"additionalProperties,omitempty"`
 Minimum *int64 `json:"minimum,omitempty"`
 Maximum *int64 `json:"maximum,omitempty"`
 MinLength *int `json:"minLength,omitempty"`
 MaxLength *int `json:"maxLength,omitempty"`
 Enum []json.RawMessage `json:"enum,omitempty"`
 Conditions []eventSchemaCondition `json:"x-conditions,omitempty"`
}

type eventSchemaCondition struct {
 When eventCondition `json:"when"`
 Required []string `json:"required,omitempty"`
 Forbidden []string `json:"forbidden,omitempty"`
}
func NewEventCatalog(ctx context.Context, db *sql.DB, ttl time.Duration) (*EventCatalog, error) {
 c := &EventCatalog{db:db, ttl:ttl}
 if _, err := c.snapshot(ctx); err != nil { return nil, err }
 return c,nil
}
func (c *EventCatalog) snapshot(ctx context.Context) (*eventSnapshot,error) {
 if err:=ctx.Err();err!=nil{return nil,err}
 c.mu.RLock()
 if c.current!=nil && time.Now().Before(c.expires){s:=c.current;c.mu.RUnlock();return s,nil}
 c.mu.RUnlock()
 c.mu.Lock()
 if c.current!=nil && time.Now().Before(c.expires){s:=c.current;c.mu.Unlock();return s,nil}
 if f:=c.flight;f!=nil{
  c.mu.Unlock()
  select{
  case <-ctx.Done():return nil,ctx.Err()
  case <-f.done:
   if err:=ctx.Err();err!=nil{return nil,err}
   return f.result,f.err
  }
 }
 f:=&eventCatalogFlight{done:make(chan struct{})}
 c.flight=f
 c.mu.Unlock()
 // Only the owner loads SQL; waiters can independently cancel. No stale
 // configuration is returned after an expiry, even on refresh failure.
 loadCtx,cancel:=context.WithTimeout(ctx,5*time.Second)
 var s *eventSnapshot
 var err error
 if c.load!=nil{s,err=c.load(loadCtx)}else{s,err=loadEventSnapshot(loadCtx,c.db)}
 cancel()
 c.mu.Lock()
 if err==nil{c.current=s;c.expires=time.Now().Add(c.ttl)}
 f.result,f.err=s,err
 c.flight=nil
 close(f.done)
 c.mu.Unlock()
 return s,err
}
func strictEventJSON(raw []byte, dst any) error {
 if len(raw)>65536 || !utf8.Valid(raw) || !noDuplicateKeys(raw) { return errors.New("invalid JSON") }
 d:=json.NewDecoder(bytes.NewReader(raw))
 d.UseNumber()
 d.DisallowUnknownFields()
 if err:=d.Decode(dst);err!=nil{return err}
 if err:=d.Decode(new(any));err!=io.EOF{return errors.New("trailing JSON")}
 return nil
}
type EventQueryer interface { QueryContext(context.Context,string,...any)(*sql.Rows,error) }
func loadEventSnapshot(ctx context.Context,db EventQueryer)(*eventSnapshot,error){
 const query=`SELECT d.event_scope,d.event_code,d.aliases,d.validation_mode,d.ext_schema,d.enabled,
 p.code,p.protocol_code,p.enabled,m.platform_event,m.mapping_config,m.enabled
 FROM sdk_event_definition d
 LEFT JOIN sdk_platform_event_mapping m ON m.definition_id=d.id
 LEFT JOIN sdk_event_platform p ON p.id=m.platform_id
 ORDER BY d.id,m.id`
 rows,err:=db.QueryContext(ctx,query)
 if err!=nil{return nil,fmt.Errorf("read event catalog: %w",err)}
 defer rows.Close()
 s:=&eventSnapshot{definitions:map[string]*eventDefinition{}}
 canonical:=map[string]*eventDefinition{}
 count:=0
 for rows.Next(){
  count++
  if count>4096{return nil,model.ErrInvalidConfig}
  var scope,code,mode string
  var aliasesRaw,schemaRaw,mappingRaw []byte
  var enabled bool
  var platform,protocol,platformEvent sql.NullString
  var platformEnabled,mappingEnabled sql.NullBool
  if err:=rows.Scan(&scope,&code,&aliasesRaw,&mode,&schemaRaw,&enabled,&platform,&protocol,&platformEnabled,&platformEvent,&mappingRaw,&mappingEnabled);err!=nil{return nil,err}
  key:=scope+"/"+code
  def:=canonical[key]
  if def==nil{
   def=&eventDefinition{mode:mode,enabled:enabled,mappings:map[string]*eventMapping{}}
   if scope!="game" && scope!="server" {return nil,model.ErrInvalidConfig}
   if mode=="schema"{
    if err:=strictEventJSON(schemaRaw,&def.schema);err!=nil || def.schema==nil || def.schema.Type!="object" || def.schema.compile(0)!=nil{return nil,model.ErrInvalidConfig}
   }else if !(mode=="legacy_role" && scope=="game" && (code=="role_login"||code=="role_create"||code=="role_offline"||code=="role_create_effective"||code=="role_active")) && !(mode=="legacy_chat" && scope=="game" && code=="role_chat") && !(mode=="legacy_server" && scope=="server" && code=="server_open"){return nil,model.ErrInvalidConfig}
   var aliases []string
   if strictEventJSON(aliasesRaw,&aliases)!=nil || len(aliases)!=0{return nil,model.ErrInvalidConfig}
   // The catalog has one canonical event name per definition; aliases are disabled.
   for _,name:=range []string{code}{
    k:=scope+"/"+name
    if name=="" || len(name)>128 || strings.TrimSpace(name)!=name || strings.Contains(name,"/") || s.definitions[k]!=nil{return nil,model.ErrInvalidConfig}
    s.definitions[k]=def
   }
   canonical[key]=def
  }
  if !platform.Valid {continue}
  if !protocol.Valid || protocol.String!="legacy_openapi_v1" || !platformEnabled.Valid || !mappingEnabled.Valid || !platformEvent.Valid{return nil,model.ErrInvalidConfig}
  m,err:=compileEventMapping(platformEvent.String,mappingRaw)
  if err!=nil{return nil,fmt.Errorf("%w: event %s mapping %s",model.ErrInvalidConfig,code,platform.String)}
  m.enabled=platformEnabled.Bool && mappingEnabled.Bool
  if def.mappings[platform.String]!=nil{return nil,model.ErrInvalidConfig}
  def.mappings[platform.String]=m
 }
 if err:=rows.Err();err!=nil{return nil,err}
 return s,nil
}
func eventObject(raw []byte)(map[string]any,error){
 var data map[string]any
 if err:=strictEventJSON(raw,&data);err!=nil || data==nil{return nil,model.ErrInvalidRoleEvent}
 return data,nil
}
func pointerParts(path string)([]string,error){
 if !strings.HasPrefix(path,"/"){return nil,model.ErrInvalidConfig}
 parts:=strings.Split(path[1:],"/")
 if len(parts)>16{return nil,model.ErrInvalidConfig}
 for i,p:=range parts{
  if p==""{return nil,model.ErrInvalidConfig}
  for j:=0;j<len(p);j++{if p[j]=='~'{if j+1>=len(p)||(p[j+1]!='0'&&p[j+1]!='1'){return nil,model.ErrInvalidConfig};j++}}
  parts[i]=strings.ReplaceAll(strings.ReplaceAll(p,"~1","/"),"~0","~")
 }
 return parts,nil
}
func compileEventMapping(name string, raw []byte)(*eventMapping,error){
 if name=="" || len(name)>128 || strings.TrimSpace(name)!=name{return nil,model.ErrInvalidConfig}
 m:=&eventMapping{event:name,enabled:true}
 if strictEventJSON(raw,&m.fields)!=nil || len(m.fields)==0 || len(m.fields)>256{return nil,model.ErrInvalidConfig}
 for i:=range m.fields{
  f:=&m.fields[i]
  var err error
  f.src,err=pointerParts(f.From)
  if err!=nil || (f.src[0]!="ext" && f.From!="/event_time_ms"){return nil,model.ErrInvalidConfig}
  f.dst,err=pointerParts(f.To)
  if err!=nil || len(f.dst)<2 || f.dst[0]!="ext"{return nil,model.ErrInvalidConfig}
  if f.When!=nil{
   if f.When.compile()!=nil || len(f.When.path)<2 || f.When.path[0]!="ext"{return nil,model.ErrInvalidConfig}
  }
  switch f.Transform{
  case "","unix_ms_to_sec","int64_to_string","cents_to_yuan_string":
   if len(f.Values)!=0{return nil,model.ErrInvalidConfig}
  case "enum_mapping":
   if len(f.Values)==0 || len(f.Values)>128{return nil,model.ErrInvalidConfig}
   f.enumValues=map[string]any{}
   for key,raw:=range f.Values{
    var value any
    if key=="" || strictEventJSON(raw,&value)!=nil{return nil,model.ErrInvalidConfig}
    switch value.(type){case string,bool,json.Number:default:return nil,model.ErrInvalidConfig}
    f.enumValues[key]=value
   }
  default:return nil,model.ErrInvalidConfig
  }
  if len(f.Default)>0{
   if strictEventJSON(f.Default,&f.fallback)!=nil || f.fallback==nil{return nil,model.ErrInvalidConfig}
   if _,err:=f.convert(f.fallback);err!=nil{return nil,model.ErrInvalidConfig}
  }
  for j:=0;j<i;j++{
   a,b:=f.dst,m.fields[j].dst
   n:=min(len(a),len(b))
   same:=true
   for k:=0;k<n;k++{if a[k]!=b[k]{same=false;break}}
   if same{return nil,model.ErrInvalidConfig}
  }
 }
 return m,nil
}
func getEventValue(data map[string]any,path []string)(any,bool){
 var v any=data
 for _,key:=range path{
  obj,ok:=v.(map[string]any);if !ok{return nil,false}
  v,ok=obj[key];if !ok{return nil,false}
 }
 return v,true
}
func setEventValue(data map[string]any,path []string,v any){
 for _,key:=range path[:len(path)-1]{
  obj,ok:=data[key].(map[string]any)
  if !ok{obj=map[string]any{};data[key]=obj}
  data=obj
 }
 data[path[len(path)-1]]=v
}
func eventInt(v any)(int64,bool){
 n,ok:=v.(json.Number)
 if !ok{return 0,false}
 i,err:=n.Int64()
 return i,err==nil
}
func convertEventValue(v any,transform string)(any,error){
 if v==nil{return nil,model.ErrInvalidRoleEvent}
 switch transform{
 case "":return v,nil
 case "unix_ms_to_sec":
  i,ok:=eventInt(v);if !ok || i<=0{return nil,model.ErrInvalidRoleEvent};return i/1000,nil
 case "int64_to_string":
  if s,ok:=v.(string);ok{v=json.Number(s)}
  i,ok:=eventInt(v);if !ok{return nil,model.ErrInvalidRoleEvent};return strconv.FormatInt(i,10),nil
 case "cents_to_yuan_string":
  i,ok:=eventInt(v);if !ok || i<0{return nil,model.ErrInvalidRoleEvent};return formatYuanFromCents(i),nil
 default:return nil,model.ErrInvalidConfig
 }
}
func (f eventField) convert(v any)(any,error){
 if f.Transform!="enum_mapping"{return convertEventValue(v,f.Transform)}
 key,ok:=v.(string)
 if !ok{return nil,model.ErrInvalidRoleEvent}
 mapped,ok:=f.enumValues[key]
 if !ok{return nil,model.ErrInvalidConfig}
 return mapped,nil
}
func (m *eventMapping) apply(data map[string]any)([]byte,error){
 out:=map[string]any{"event":m.event,"ext":map[string]any{}}
 for _,f:=range m.fields{
  if f.When!=nil && !f.When.matches(data){continue}
  v,ok:=getEventValue(data,f.src)
  if !ok && len(f.Default)>0{v,ok=f.fallback,true}
  if !ok{if f.Required{return nil,model.ErrInvalidRoleEvent};continue}
  if str,ok:=v.(string);f.OmitEmpty && ok && str==""{continue}
  v,err:=f.convert(v);if err!=nil{return nil,err}
  setEventValue(out,f.dst,v)
 }
 return json.Marshal(out)
}
func (s *eventSchema) compile(depth int)error{
 if s==nil || depth>16{return model.ErrInvalidConfig}
 if utf8.RuneCountInString(s.Title)>128 || utf8.RuneCountInString(s.Description)>2048{return model.ErrInvalidConfig}
 if len(s.Examples)>0{
  var examples []json.RawMessage
  if bytes.Equal(bytes.TrimSpace(s.Examples),[]byte("null")) || strictEventJSON(s.Examples,&examples)!=nil || examples==nil || len(examples)>16{return model.ErrInvalidConfig}
  for _,example:=range examples{
   var value any
   if strictEventJSON(example,&value)!=nil{return model.ErrInvalidConfig}
  }
 }
 switch s.Type{
 case "object":
  if s.AdditionalProperties==nil || *s.AdditionalProperties || len(s.Properties)>128{return model.ErrInvalidConfig}
  for _,key:=range s.Required{if s.Properties[key]==nil{return model.ErrInvalidConfig}}
  for _,p:=range s.Properties{if p.compile(depth+1)!=nil{return model.ErrInvalidConfig}}
  if len(s.Conditions)>32{return model.ErrInvalidConfig}
  for i:=range s.Conditions{
   rule:=&s.Conditions[i]
   if rule.When.compile()!=nil || len(rule.When.path)!=1{return model.ErrInvalidConfig}
   conditionProperty:=s.Properties[rule.When.path[0]]
   if conditionProperty==nil || (conditionProperty.Type!="string" && conditionProperty.Type!="integer" && conditionProperty.Type!="boolean"){return model.ErrInvalidConfig}
   seen:=map[string]bool{}
   for _,key:=range append(append([]string{},rule.Required...),rule.Forbidden...){
    if s.Properties[key]==nil || seen[key]{return model.ErrInvalidConfig};seen[key]=true
   }
  }
 case "integer","string","boolean":
  if len(s.Properties)>0 || len(s.Required)>0 || len(s.Conditions)>0 || s.AdditionalProperties!=nil{return model.ErrInvalidConfig}
 default:return model.ErrInvalidConfig
 }
 if (s.Minimum!=nil||s.Maximum!=nil)&&s.Type!="integer"{return model.ErrInvalidConfig}
 if (s.MinLength!=nil||s.MaxLength!=nil||s.NonBlank||s.Trimmed)&&s.Type!="string"{return model.ErrInvalidConfig}
 if s.MaxEventTime&&s.Type!="integer"{return model.ErrInvalidConfig}
 if s.Minimum!=nil && s.Maximum!=nil && *s.Minimum>*s.Maximum{return model.ErrInvalidConfig}
 if s.MinLength!=nil && *s.MinLength<0 || s.MaxLength!=nil && *s.MaxLength<0 || s.MinLength!=nil && s.MaxLength!=nil && *s.MinLength>*s.MaxLength{return model.ErrInvalidConfig}
 return nil
}
func (s *eventSchema) valid(v any)bool{return s.validAt(v,0)}
func (s *eventSchema) validAt(v any,at int64)bool{
 switch s.Type{
 case "object":
  obj,ok:=v.(map[string]any);if !ok{return false}
  for _,k:=range s.Required{if _,ok:=obj[k];!ok{return false}}
  for k,value:=range obj{p:=s.Properties[k];if p==nil || !p.validAt(value,at){return false}}
  for _,rule:=range s.Conditions{
   if !rule.When.matches(obj){continue}
   for _,key:=range rule.Required{if _,ok:=obj[key];!ok{return false}}
   for _,key:=range rule.Forbidden{if _,ok:=obj[key];ok{return false}}
  }
 case "integer":
  i,ok:=eventInt(v);if !ok || s.Minimum!=nil && i<*s.Minimum || s.Maximum!=nil && i>*s.Maximum || s.MaxEventTime && (at<=0||i>at){return false}
 case "string":
  str,ok:=v.(string);if !ok{return false}
  if s.NonBlank&&strings.TrimSpace(str)=="" || s.Trimmed&&strings.TrimSpace(str)!=str{return false}
  n:=utf8.RuneCountInString(str)
  if s.MinLength!=nil && n<*s.MinLength || s.MaxLength!=nil && n>*s.MaxLength{return false}
 case "boolean":
  if _,ok:=v.(bool);!ok{return false}
 default:return false
 }
 if len(s.Enum)>0{
  b,err:=json.Marshal(v);if err!=nil{return false}
  for _,e:=range s.Enum{var compact bytes.Buffer;if json.Compact(&compact,e)==nil && bytes.Equal(b,compact.Bytes()){return true}}
  return false
 }
 return true
}
func (d *eventDefinition) prepareGame(raw []byte,data map[string]any)(map[string]any,error){
 if d.mode=="legacy_chat"{
  normalized,err:=normalizeGameEvent(raw);if err!=nil{return nil,err}
  if _,err:=validateChatEvent(normalized);err!=nil{return nil,err}
  return eventObject(normalized)
 }
 if d.mode=="legacy_role"{
  // Preserve game protocol validation without building an unused platform body.
  normalized,err:=normalizeGameEvent(raw);if err!=nil{return nil,err}
  var e gameEventEnvelope
  if !noDuplicateKeys(normalized)||json.Unmarshal(normalized,&e)!=nil{return nil,model.ErrInvalidRoleEvent}
  if _,_,_,err:=validateRoleEvent(e);err!=nil{return nil,err}
  return eventObject(normalized)
 }
 at,ok:=eventInt(data["event_time_ms"])
 if len(data)!=3||!ok||at<=0||d.schema==nil{return nil,model.ErrInvalidRoleEvent}
 if !d.schema.validAt(data["ext"],at){if data["event"]=="role_chat"{return nil,model.ErrInvalidChat};return nil,model.ErrInvalidRoleEvent}
 return data,nil
}
func (s *eventSnapshot) gameData(raw []byte)(string,map[string]any,error){
 var envelope gameEventEnvelope
 if json.Unmarshal(raw,&envelope)!=nil{return "",nil,model.ErrInvalidRoleEvent}
 d:=s.definitions["game/"+envelope.Event]
 if d==nil{return "",nil,model.ErrUnsupportedGameEvent}
 data,err:=eventObject(raw);if err!=nil{return "",nil,err}
 if !d.enabled{return "",nil,model.ErrDisabled}
 data,err=d.prepareGame(raw,data);if err!=nil{return "",nil,err}
 return envelope.Event,data,nil
}
func (s *eventSnapshot) mapGame(event string,data map[string]any,channel string)([]byte,error){
 d:=s.definitions["game/"+event]
 m:=d.mappings[channel];if m==nil || !m.enabled{return nil,model.ErrInvalidConfig}
 return m.apply(data)
}
func (s *eventSnapshot) hasGameMapping(event,channel string)bool{
 d:=s.definitions["game/"+event]
 if d==nil{return false}
 m:=d.mappings[channel]
 return m!=nil&&m.enabled
}
func (s *eventSnapshot) game(raw []byte,channel string)([]byte,error){
 event,data,err:=s.gameData(raw);if err!=nil{return nil,err}
 return s.mapGame(event,data,channel)
}
func (s *eventSnapshot) server(input model.ServerEventRequest,raw []byte)(*eventDefinition,map[string]any,error){
 d:=s.definitions["server/"+input.Event]
 if d==nil{return nil,nil,model.ErrUnsupportedServerEvent}
 if !d.enabled{return nil,nil,model.ErrDisabled}
 data,err:=eventObject(raw);if err!=nil{return nil,nil,model.ErrInvalidServerEvent}
 if d.mode=="legacy_server"{
  if _,err:=validateServerEvent(input);err!=nil{return nil,nil,err}
  if input.EventTimeMS!=nil{data["ext"].(map[string]any)["open_at_ms"]=json.Number(strconv.FormatInt(*input.EventTimeMS,10))}
 }else{
  at,ok:=eventInt(data["event_time_ms"])
  if len(data)!=6||!ok||at<=0||d.schema==nil||!d.schema.validAt(data["ext"],at){return nil,nil,model.ErrInvalidServerEvent}
  for _,key:=range []string{"game_code","region_code","server_group_code","event"}{v,ok:=data[key].(string);if !ok||!validServerEventString(v,128){return nil,nil,model.ErrInvalidServerEvent}}
 }
 return d,data,nil
}

// ValidateEventCatalog uses exactly the runtime compiler, including aliases,
// schema and mapping checks, on a database or an uncommitted transaction.
func ValidateEventCatalog(ctx context.Context,q EventQueryer) error {
 _,err:=loadEventSnapshot(ctx,q)
 return err
}

// ValidateEventRule validates raw config before MySQL JSON normalization.
func ValidateEventRule(mode string,schema []byte,event string,mapping []byte) error {
 if mode=="schema"{
  var s *eventSchema
  if strictEventJSON(schema,&s)!=nil || s==nil || s.Type!="object" || s.compile(0)!=nil{return model.ErrInvalidConfig}
 }else if mode!=""{
  var s map[string]any
  if strictEventJSON(schema,&s)!=nil || s==nil || len(s)!=0{return model.ErrInvalidConfig}
 }
 if event!=""{_,err:=compileEventMapping(event,mapping);return err}
 return nil
}

// PreviewEvent never performs routing, signing, HTTP or persistent writes.
func PreviewEvent(ctx context.Context,q EventQueryer,scope,channel string,raw []byte)([]byte,error){
 s,err:=loadEventSnapshot(ctx,q);if err!=nil{return nil,err}
 if scope=="game"{
  return s.game(raw,channel)
 }
 if scope!="server"{return nil,model.ErrInvalidConfig}
 var input model.ServerEventRequest
 if strictEventJSON(raw,&input)!=nil{return nil,model.ErrInvalidServerEvent}
 d,data,err:=s.server(input,raw);if err!=nil{return nil,err}
 m:=d.mappings[channel];if m==nil||!m.enabled{return nil,model.ErrInvalidConfig}
 return m.apply(data)
}
