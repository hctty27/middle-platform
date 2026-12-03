package api

import (
 "context"
 "crypto/sha256"
 "database/sql"
 "encoding/hex"
 "encoding/json"
 "errors"
 "fmt"
 "log/slog"
 "net/http"
 "regexp"
 "strings"
 "unicode/utf8"

 "hitall.com/middle-platform/sdk-service/eventconfig"
)

type eventAdminDefinition struct {
 Scope string `json:"scope"`
 Code string `json:"code"`
 Name string `json:"name"`
 Aliases []string `json:"aliases"`
 ValidationMode string `json:"validationMode"`
 Schema json.RawMessage `json:"schema"`
 Enabled *bool `json:"enabled"`
}
type eventAdminPlatform struct {
 Code string `json:"code"`
 Name string `json:"name"`
 Protocol string `json:"protocol"`
 Enabled *bool `json:"enabled"`
}
type eventAdminMapping struct {
 Scope string `json:"scope"`
 EventCode string `json:"eventCode"`
 PlatformCode string `json:"platformCode"`
 PlatformEvent string `json:"platformEvent"`
 Rules json.RawMessage `json:"rules"`
 Enabled *bool `json:"enabled"`
 Version int64 `json:"version,omitempty"`
}
type eventAdminCatalog struct {
 Revision string `json:"revision"`
 Definitions []eventAdminDefinition `json:"definitions"`
 Platforms []eventAdminPlatform `json:"platforms"`
 Mappings []eventAdminMapping `json:"mappings"`
}
func registerEventAdminRoutes(mux *http.ServeMux,db *sql.DB){
 h:=&adminStore{db:db}
 mux.HandleFunc("GET /api/sdk/admin/event-catalog",h.getEventCatalog)
 mux.HandleFunc("PUT /api/sdk/admin/event-catalog",h.publishEventCatalog)
 mux.HandleFunc("POST /api/sdk/admin/event-catalog/preview",h.previewEventCatalog)
}

func readEventCatalog(ctx context.Context,q eventconfig.Queryer)(eventAdminCatalog,error){
 c:=eventAdminCatalog{Definitions:[]eventAdminDefinition{},Platforms:[]eventAdminPlatform{},Mappings:[]eventAdminMapping{}}
 rows,err:=q.QueryContext(ctx,`SELECT event_scope,event_code,event_name,aliases,validation_mode,ext_schema,enabled FROM sdk_event_definition ORDER BY event_scope,event_code`)
 if err!=nil{return c,err}
 for rows.Next(){
  var d eventAdminDefinition
  var aliases []byte
  var enabled bool
  if err=rows.Scan(&d.Scope,&d.Code,&d.Name,&aliases,&d.ValidationMode,&d.Schema,&enabled);err!=nil{rows.Close();return c,err}
  if err=json.Unmarshal(aliases,&d.Aliases);err!=nil{rows.Close();return c,err}
  d.Enabled=&enabled;c.Definitions=append(c.Definitions,d)
 }
 err=rows.Err();rows.Close();if err!=nil{return c,err}
 rows,err=q.QueryContext(ctx,`SELECT code,name,protocol_code,enabled FROM sdk_event_platform ORDER BY code`)
 if err!=nil{return c,err}
 for rows.Next(){
  var p eventAdminPlatform
  var enabled bool
  if err=rows.Scan(&p.Code,&p.Name,&p.Protocol,&enabled);err!=nil{rows.Close();return c,err}
  p.Enabled=&enabled;c.Platforms=append(c.Platforms,p)
 }
 err=rows.Err();rows.Close();if err!=nil{return c,err}
 rows,err=q.QueryContext(ctx,`SELECT d.event_scope,d.event_code,p.code,m.platform_event,m.mapping_config,m.enabled,m.version
 FROM sdk_platform_event_mapping m JOIN sdk_event_definition d ON d.id=m.definition_id
 JOIN sdk_event_platform p ON p.id=m.platform_id ORDER BY d.event_scope,d.event_code,p.code`)
 if err!=nil{return c,err}
 for rows.Next(){
  var m eventAdminMapping
  var enabled bool
  if err=rows.Scan(&m.Scope,&m.EventCode,&m.PlatformCode,&m.PlatformEvent,&m.Rules,&enabled,&m.Version);err!=nil{rows.Close();return c,err}
  m.Enabled=&enabled;c.Mappings=append(c.Mappings,m)
 }
 err=rows.Err();rows.Close();if err!=nil{return c,err}
 raw,err:=json.Marshal(c);if err!=nil{return c,err}
 hash:=sha256.Sum256(raw);c.Revision=hex.EncodeToString(hash[:])
 return c,nil
}

var eventCodePattern=regexp.MustCompile("^[a-z][a-z0-9_]{0,127}$")
func catalogName(s string,n int)bool{return strings.TrimSpace(s)==s && s!="" && utf8.RuneCountInString(s)<=n}
func definitionKey(scope,code string)string{return scope+"/"+code}
func mappingKey(m eventAdminMapping)string{return definitionKey(m.Scope,m.EventCode)+"/"+m.PlatformCode}
var legacyEventModes=map[string]string{
 "game/role_login":"legacy_role","game/role_create":"legacy_role","game/role_offline":"legacy_role",
 "game/role_create_effective":"legacy_role","game/role_active":"legacy_role","game/role_chat":"legacy_chat",
 "server/server_open":"legacy_server",
}
var legacyEventAliases=map[string]string{
 "game/role_login":"login","game/role_offline":"offline","game/role_create_effective":"efficient_create_role","game/role_chat":"chat",
}
func validateAdminCatalog(c eventAdminCatalog)error{
 if c.Definitions==nil||c.Platforms==nil||c.Mappings==nil||len(c.Definitions)>512||len(c.Platforms)>64||len(c.Mappings)>2048{return errors.New("配置列表缺失或超过上限")}
 defs:=map[string]bool{};names:=map[string]bool{};platforms:=map[string]bool{};mappings:=map[string]bool{}
 reserved:=map[string]bool{}
 for key:=range legacyEventModes{reserved[key]=true}
 for key,alias:=range legacyEventAliases{scope,_,_:=strings.Cut(key,"/");reserved[definitionKey(scope,alias)]=true}
 for _,d:=range c.Definitions{
  key:=definitionKey(d.Scope,d.Code)
  if (d.Scope!="game"&&d.Scope!="server")||!eventCodePattern.MatchString(d.Code)||!catalogName(d.Name,128)||d.Enabled==nil||d.Aliases==nil||len(d.Aliases)>32||defs[key]{return fmt.Errorf("事件定义不合法：%s",key)}
  if mode,ok:=legacyEventModes[key];ok{
   alias:=legacyEventAliases[key]
   if d.ValidationMode!=mode || alias==""&&len(d.Aliases)!=0 || alias!=""&&(len(d.Aliases)!=1||d.Aliases[0]!=alias){return fmt.Errorf("存量事件必须保留协议及别名：%s",key)}
  }else if d.ValidationMode!="schema"||reserved[key]{return fmt.Errorf("新增事件必须使用 schema 且不能占用旧协议：%s",key)}
  for _,name:=range append([]string{d.Code},d.Aliases...){
   k:=definitionKey(d.Scope,name)
   if !eventCodePattern.MatchString(name)||names[k]||reserved[k]&&legacyEventModes[key]==""{return fmt.Errorf("事件编码或别名冲突：%s",k)}
   names[k]=true
  }
  if err:=eventconfig.ValidateRule(d.ValidationMode,d.Schema,"",nil);err!=nil{return fmt.Errorf("事件 Schema 不合法：%s",key)}
  defs[key]=true
 }
 // Built-in identities cannot be physically removed; disable them explicitly.
 for key:=range legacyEventModes{if !defs[key]{return fmt.Errorf("存量事件不可删除，请禁用：%s",key)}}
 for _,p:=range c.Platforms{
  if !eventCodePattern.MatchString(p.Code)||len(p.Code)>64||!catalogName(p.Name,128)||p.Protocol!="legacy_openapi_v1"||p.Enabled==nil||platforms[p.Code]{return fmt.Errorf("平台配置不合法：%s",p.Code)}
  platforms[p.Code]=true
 }
 for _,key:=range []string{"fangzhou","wanxin"}{if !platforms[key]{return fmt.Errorf("存量平台不可删除，请禁用：%s",key)}}
 for _,m:=range c.Mappings{
  k:=mappingKey(m)
  if !defs[definitionKey(m.Scope,m.EventCode)]||!platforms[m.PlatformCode]||!catalogName(m.PlatformEvent,128)||m.Enabled==nil||mappings[k]{return fmt.Errorf("映射配置不合法：%s",k)}
  if eventconfig.ValidateRule("",nil,m.PlatformEvent,m.Rules)!=nil{return fmt.Errorf("映射规则不合法：%s",k)}
  mappings[k]=true
 }
 return nil
}

// Stage all changes under the same revision row lock as existing SDK config
// writes. Stable natural keys preserve IDs; foreign keys protect references.
func stageEventCatalog(ctx context.Context,tx *sql.Tx,old,c eventAdminCatalog)error{
 defs:=map[string]bool{};platforms:=map[string]bool{};mappings:=map[string]bool{}
 for _,d:=range c.Definitions{
  aliases,err:=json.Marshal(d.Aliases);if err!=nil{return err}
  _,err=tx.ExecContext(ctx,`INSERT INTO sdk_event_definition(event_scope,event_code,event_name,aliases,validation_mode,ext_schema,enabled)
 VALUES(?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE event_name=VALUES(event_name),aliases=VALUES(aliases),
 validation_mode=VALUES(validation_mode),ext_schema=VALUES(ext_schema),enabled=VALUES(enabled)`,d.Scope,d.Code,d.Name,aliases,d.ValidationMode,[]byte(d.Schema),*d.Enabled)
  if err!=nil{return err};defs[definitionKey(d.Scope,d.Code)]=true
 }
 for _,p:=range c.Platforms{
  _,err:=tx.ExecContext(ctx,`INSERT INTO sdk_event_platform(code,name,protocol_code,enabled) VALUES(?,?,?,?)
 ON DUPLICATE KEY UPDATE name=VALUES(name),protocol_code=VALUES(protocol_code),enabled=VALUES(enabled)`,p.Code,p.Name,p.Protocol,*p.Enabled)
  if err!=nil{return err};platforms[p.Code]=true
 }
 for _,m:=range c.Mappings{
  var platformID,definitionID int64
  if err:=tx.QueryRowContext(ctx,"SELECT id FROM sdk_event_platform WHERE code=?",m.PlatformCode).Scan(&platformID);err!=nil{return err}
  if err:=tx.QueryRowContext(ctx,"SELECT id FROM sdk_event_definition WHERE event_scope=? AND event_code=?",m.Scope,m.EventCode).Scan(&definitionID);err!=nil{return err}
  _,err:=tx.ExecContext(ctx,`INSERT INTO sdk_platform_event_mapping(platform_id,definition_id,platform_event,mapping_config,enabled)
 VALUES(?,?,?,?,?)
 ON DUPLICATE KEY UPDATE version=version+IF(platform_event<>VALUES(platform_event) OR mapping_config<>CAST(VALUES(mapping_config) AS JSON) OR enabled<>VALUES(enabled),1,0),
 platform_event=VALUES(platform_event),mapping_config=VALUES(mapping_config),enabled=VALUES(enabled)`,platformID,definitionID,m.PlatformEvent,[]byte(m.Rules),*m.Enabled)
  if err!=nil{return err};mappings[mappingKey(m)]=true
 }
 for _,m:=range old.Mappings{if !mappings[mappingKey(m)]{
  if _,err:=tx.ExecContext(ctx,`DELETE m FROM sdk_platform_event_mapping m JOIN sdk_event_platform p ON p.id=m.platform_id JOIN sdk_event_definition d ON d.id=m.definition_id WHERE p.code=? AND d.event_scope=? AND d.event_code=?`,m.PlatformCode,m.Scope,m.EventCode);err!=nil{return err}
 }}
 for _,d:=range old.Definitions{if !defs[definitionKey(d.Scope,d.Code)]{
  if _,err:=tx.ExecContext(ctx,"DELETE FROM sdk_event_definition WHERE event_scope=? AND event_code=?",d.Scope,d.Code);err!=nil{return err}
 }}
 for _,p:=range old.Platforms{if !platforms[p.Code]{
  var used int
  if err:=tx.QueryRowContext(ctx,`SELECT COUNT(*) FROM sdk_channel_app WHERE JSON_UNQUOTE(JSON_EXTRACT(config,'$.eventReportChannel'))=?`,p.Code).Scan(&used);err!=nil{return err}
  if used>0{return errors.New("platform is referenced by a channel app")}
  if _,err:=tx.ExecContext(ctx,"DELETE FROM sdk_event_platform WHERE code=?",p.Code);err!=nil{return err}
 }}
 return eventconfig.Validate(ctx,tx)
}
func (h *adminStore) getEventCatalog(w http.ResponseWriter,r *http.Request){
 if h.db==nil{adminError(w,503,"数据库不可用");return}
 tx,err:=h.db.BeginTx(r.Context(),&sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true})
 if err!=nil{adminError(w,500,"读取事件配置失败");return};defer tx.Rollback()
 c,err:=readEventCatalog(r.Context(),tx)
 if err!=nil||tx.Commit()!=nil{adminError(w,500,"读取事件配置失败");return}
 writeJSON(w,200,c)
}
func (h *adminStore) publishEventCatalog(w http.ResponseWriter,r *http.Request){
 var input eventAdminCatalog
 if !adminDecode(w,r,&input){return}
 if len(input.Revision)!=64{adminError(w,400,"必须提供读取时的 revision");return}
 if err:=validateAdminCatalog(input);err!=nil{adminError(w,400,err.Error());return}
 if h.db==nil{adminError(w,503,"数据库不可用");return}
 ctx:=r.Context()
 tx,err:=h.db.BeginTx(ctx,nil);if err!=nil{adminError(w,500,"开启配置事务失败");return};defer tx.Rollback()
 if txLockRevision(ctx,tx)!=nil{adminError(w,500,"锁定配置失败");return}
 old,err:=readEventCatalog(ctx,tx);if err!=nil{adminError(w,500,"读取事件配置失败");return}
 if old.Revision!=input.Revision{adminError(w,409,"事件配置已变化，请重新加载");return}
 if err:=stageEventCatalog(ctx,tx,old,input);err!=nil{
  if eventconfig.IsConfigError(err){adminError(w,400,"事件配置未通过运行时校验")}else{slog.Error("事件配置保存失败","error",err);adminError(w,409,"无法保存事件配置，请检查引用和约束")}
  return
 }
 out,err:=readEventCatalog(ctx,tx);if err!=nil||tx.Commit()!=nil{adminError(w,500,"提交事件配置失败");return}
 writeJSON(w,200,out)
}

func (h *adminStore) previewEventCatalog(w http.ResponseWriter,r *http.Request){
 var input struct {
  Scope string `json:"scope"`
  PlatformCode string `json:"platformCode"`
  Body json.RawMessage `json:"body"`
  Catalog *eventAdminCatalog `json:"catalog,omitempty"`
 }
 if !adminDecode(w,r,&input){return}
 if (input.Scope!="game"&&input.Scope!="server")||!eventCodePattern.MatchString(input.PlatformCode)||len(input.Body)==0{adminError(w,400,"预览参数不合法");return}
 if h.db==nil{adminError(w,503,"数据库不可用");return}
 ctx:=r.Context()
 var q eventconfig.Queryer=h.db
 if input.Catalog!=nil{
  if err:=validateAdminCatalog(*input.Catalog);err!=nil{adminError(w,400,err.Error());return}
  tx,err:=h.db.BeginTx(ctx,nil);if err!=nil{adminError(w,500,"开启预览事务失败");return};defer tx.Rollback()
  if txLockRevision(ctx,tx)!=nil{adminError(w,500,"锁定配置失败");return}
  old,err:=readEventCatalog(ctx,tx);if err!=nil{adminError(w,500,"读取事件配置失败");return}
  if old.Revision!=input.Catalog.Revision{adminError(w,409,"事件配置已变化，请重新加载");return}
  if err:=stageEventCatalog(ctx,tx,old,*input.Catalog);err!=nil{
   if eventconfig.IsConfigError(err){adminError(w,400,"草稿配置未通过校验")}else{slog.Error("事件配置预览失败","error",err);adminError(w,409,"草稿配置无法应用，请检查引用和约束")};return
  }
  q=tx // Never commit this transaction; preview must not publish the draft.
 }
 out,err:=eventconfig.Preview(ctx,q,input.Scope,input.PlatformCode,input.Body)
 if err!=nil{
  if eventconfig.IsConfigError(err){adminError(w,400,"事件参数、平台支持范围或映射配置不合法")}else{adminError(w,500,"事件预览失败")}
  return
 }
 writeJSON(w,200,map[string]any{"body":json.RawMessage(out),"sent":false})
}
