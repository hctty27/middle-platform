<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { sdkAdminApi, apiErrorMessage } from '../../api/http'
import { registerUnsavedChecker } from '../../app/unsavedChanges'
import EventMappingEditor from './EventMappingEditor.vue'
import EventSchemaEditor from './EventSchemaEditor.vue'

type Scope = 'game' | 'server'
interface Definition { scope: Scope; code: string; name: string; aliases: string[]; validationMode: string; schema: unknown; enabled: boolean }
interface Platform { code: string; name: string; protocol: string; enabled: boolean }
interface Mapping { scope: Scope; eventCode: string; platformCode: string; platformEvent: string; rules: unknown; enabled: boolean; version?: number }
interface Catalog { revision: string; definitions: Definition[]; platforms: Platform[]; mappings: Mapping[] }
type Tab = 'definitions' | 'platforms' | 'mappings' | 'preview'
const path = '/admin/event-catalog'
const draft = ref<Catalog | null>(null)
const baseline = ref('')
const busy = ref(false)
const tab = ref<Tab>('definitions')
const search = ref('')
const pretty = (value: unknown) => JSON.stringify(value, null, 2)
const clone = <T,>(value: T): T => JSON.parse(JSON.stringify(value)) as T
const dirty = computed(() => draft.value !== null && JSON.stringify(draft.value) !== baseline.value)
const unregister = registerUnsavedChecker(() => dirty.value, () => {
  draft.value = baseline.value ? JSON.parse(baseline.value) as Catalog : null
})
onUnmounted(unregister)

const definitions = computed(() => (draft.value?.definitions ?? []).filter(d =>
  (d.code + ' ' + d.name).toLowerCase().includes(search.value.toLowerCase())))
const platforms = computed(() => (draft.value?.platforms ?? []).filter(p =>
  (p.code + ' ' + p.name).toLowerCase().includes(search.value.toLowerCase())))
const mappings = computed(() => (draft.value?.mappings ?? []).filter(m =>
  [m.eventCode, m.platformCode, m.platformEvent].join(' ').toLowerCase().includes(search.value.toLowerCase())))
const builtIn = (d: Definition) => ['game/role_login','game/role_create','game/role_offline','game/role_create_effective','game/role_active','game/role_chat','server/server_open'].includes(d.scope+'/'+d.code)
const builtInPlatform = (p: Platform) => ['fangzhou','wanxin'].includes(p.code)
const defKey = (d: Definition) => d.scope + '/' + d.code
const mapKey = (m: Mapping) => m.scope + '/' + m.eventCode + '/' + m.platformCode
const validCode = (s: string) => /^[a-z][a-z0-9_]{0,127}$/.test(s)

function accept(c: Catalog) {
  draft.value = clone(c)
  baseline.value = JSON.stringify(draft.value)
}
async function reload() {
  if (busy.value) return
  if (dirty.value) {
    try { await ElMessageBox.confirm('重新加载将丢弃未发布修改。', '确认重新加载', { type: 'warning' }) } catch { return }
  }
  busy.value = true
  try { accept((await sdkAdminApi.get<Catalog>(path)).data) }
  catch (e) { ElMessage.error(apiErrorMessage(e, '加载事件配置失败')) }
  finally { busy.value = false }
}
async function publish() {
  if (!draft.value || busy.value || !dirty.value) return
  try { await ElMessageBox.confirm('该配置对所有游戏和环境生效，发布后服务按缓存周期加载。确认发布？', '发布全局事件配置', { type: 'warning' }) } catch { return }
  busy.value = true
  try { accept((await sdkAdminApi.put<Catalog>(path, draft.value)).data); ElMessage.success('事件配置已发布') }
  catch (e) { ElMessage.error(apiErrorMessage(e, '发布失败，修改已保留')) }
  finally { busy.value = false }
}
function parseSafe(text: string): unknown {
  const value: unknown = JSON.parse(text)
  function inspect(x: unknown): void {
    if (typeof x === 'number' && Number.isInteger(x) && !Number.isSafeInteger(x)) throw new Error('配置整数超出浏览器安全范围，请使用字符串或服务端接口')
    if (x !== null && typeof x === 'object') Object.values(x).forEach(inspect)
  }
  inspect(value)
  return value
}

const editKind = ref<'definitions' | 'platforms' | 'mappings'>('definitions')
const editing = ref(false)
const originalKey = ref('')
const definition = ref<Definition>({ scope:'game',code:'',name:'',aliases:[],validationMode:'schema',schema:{},enabled:true })
const platform = ref<Platform>({code:'',name:'',protocol:'legacy_openapi_v1',enabled:true})
const mapping = ref<Mapping>({scope:'game',eventCode:'',platformCode:'',platformEvent:'',rules:[],enabled:true})
const jsonText = ref('')
const definitionChoice = ref('')
const editorError = ref('')
const reusableMappings = computed(() => (draft.value?.mappings ?? []).filter(m => mapKey(m) !== originalKey.value).map(m => ({key:mapKey(m),label:m.platformCode+' / '+m.eventCode+' → '+m.platformEvent,rules:m.rules})))
function openDefinition(row?: Definition) {
  editKind.value = 'definitions'; originalKey.value = row ? defKey(row) : ''
  definition.value = row ? clone(row) : {scope:'game',code:'',name:'',aliases:[],validationMode:'schema',schema:{type:'object',additionalProperties:false,properties:{},required:[]},enabled:true}
  jsonText.value = pretty(definition.value.schema); editorError.value=''; editing.value = true
}
function openPlatform(row?: Platform) {
  editKind.value = 'platforms'; originalKey.value = row?.code ?? ''
  platform.value = row ? clone(row) : {code:'',name:'',protocol:'legacy_openapi_v1',enabled:true}
  editorError.value=''; editing.value = true
}
function openMapping(row?: Mapping) {
  editKind.value = 'mappings'; originalKey.value = row ? mapKey(row) : ''
  mapping.value = row ? clone(row) : {scope:'game',eventCode:'',platformCode:'',platformEvent:'',rules:[],enabled:true}
  definitionChoice.value = row ? row.scope+'/'+row.eventCode : ''
  jsonText.value = row ? pretty(row.rules) : pretty([{from:'/ext/value',to:'/ext/value',required:true}])
  editorError.value=''; editing.value = true
}
function saveEditor() {
  const c = draft.value
  if (!c) return
  try {
    if (editKind.value === 'definitions') {
      const d = clone(definition.value)
      d.aliases = []
      d.schema = parseSafe(jsonText.value)
      if (!validCode(d.code) || !d.name.trim() || !d.schema || typeof d.schema !== 'object' || Array.isArray(d.schema)) throw new Error('请填写合法事件编码、名称及 Schema 对象')
      const key = defKey(d)
      if (c.definitions.some(x=>defKey(x)===key && key!==originalKey.value)) throw new Error('事件编码已存在')
      const i=c.definitions.findIndex(x=>defKey(x)===originalKey.value)
      if(i<0)c.definitions.push(d);else c.definitions.splice(i,1,d)
    } else if(editKind.value === 'platforms') {
      const p=clone(platform.value)
      if (!validCode(p.code) || p.code.length>64 || !p.name.trim()) throw new Error('请填写合法平台编码和名称')
      if (c.platforms.some(x=>x.code===p.code && p.code!==originalKey.value)) throw new Error('平台编码已存在')
      const i=c.platforms.findIndex(x=>x.code===originalKey.value)
      if(i<0)c.platforms.push(p);else c.platforms.splice(i,1,p)
    } else {
      const m=clone(mapping.value), d=c.definitions.find(x=>defKey(x)===definitionChoice.value)
      if(!d || !c.platforms.some(x=>x.code===m.platformCode) || !m.platformEvent.trim()) throw new Error('请选择事件、平台并填写平台事件名')
      m.scope=d.scope;m.eventCode=d.code;m.rules=parseSafe(jsonText.value)
      if(!Array.isArray(m.rules)||!m.rules.length)throw new Error('映射规则必须是非空 JSON 数组')
      const key=mapKey(m)
      if(c.mappings.some(x=>mapKey(x)===key&&key!==originalKey.value))throw new Error('该事件与平台的映射已存在')
      const i=c.mappings.findIndex(x=>mapKey(x)===originalKey.value)
      if(i<0)c.mappings.push(m);else c.mappings.splice(i,1,m)
    }
    editing.value=false
  } catch(e) { editorError.value=e instanceof Error?e.message:'配置不合法' }
}
async function removeDefinition(d: Definition) {
  if(!draft.value || builtIn(d))return
  try {await ElMessageBox.confirm('删除事件将同时移除其平台映射，发布后生效。','删除事件',{type:'warning'})}catch{return}
  draft.value.definitions=draft.value.definitions.filter(x=>defKey(x)!==defKey(d))
  draft.value.mappings=draft.value.mappings.filter(m=>m.scope!==d.scope||m.eventCode!==d.code)
}
async function removePlatform(p: Platform) {
  if(!draft.value || builtInPlatform(p))return
  try {await ElMessageBox.confirm('删除平台将同时移除其映射；有渠道引用时服务端会拒绝。','删除平台',{type:'warning'})}catch{return}
  draft.value.platforms=draft.value.platforms.filter(x=>x.code!==p.code)
  draft.value.mappings=draft.value.mappings.filter(m=>m.platformCode!==p.code)
}
function removeMapping(m: Mapping) {
  if(draft.value)draft.value.mappings=draft.value.mappings.filter(x=>mapKey(x)!==mapKey(m))
}

const previewScope=ref<Scope>('game')
const previewPlatform=ref('fangzhou')
const previewDraft=ref(true)
const previewBody=ref(pretty({event:'role_login',event_time_ms:1793700000123,ext:{role:{open_id:'u1',role_id:'r1',role_name:'角色',original_server_id:'s1',original_server_name:'一区'}}}))
const previewOutput=ref('')
const previewError=ref('')
async function preview() {
  if(!draft.value || busy.value)return
  previewOutput.value='';previewError.value=''
  try {
    // Validate syntax locally, but transmit the original JSON to preserve int64.
    JSON.parse(previewBody.value)
    const header=JSON.stringify({scope:previewScope.value,platformCode:previewPlatform.value,...(previewDraft.value?{catalog:draft.value}:{})})
    const body=header.slice(0,-1)+',"body":'+previewBody.value+'}'
    busy.value=true
    const res=await sdkAdminApi.post(path+'/preview',body,{responseType:'text',transformResponse:[(data:unknown)=>data]})
    previewOutput.value=typeof res.data==='string'?res.data:pretty(res.data)
  }catch(e){previewError.value=e instanceof SyntaxError?'游戏请求不是合法 JSON':apiErrorMessage(e,'模拟失败')}
  finally{busy.value=false}
}
onMounted(()=>void reload())
</script>

<template>
 <main class="channel-page">
  <div class="page-heading">
   <div><div class="eyebrow">EVENT CATALOG</div><h1>事件管理</h1><p class="muted">全局事件定义、上报平台与字段映射。不受顶部当前游戏选择影响。</p></div>
   <div class="panel-actions"><el-tag v-if="dirty" type="warning">未发布</el-tag><el-button :disabled="busy" @click="reload">重新加载</el-button><el-button type="primary" :loading="busy" :disabled="!dirty" @click="publish">发布配置</el-button></div>
  </div>
  <el-alert title="修改先保存在页面草稿中。建议先模拟，再发布；不会真实发送平台请求。" type="info" :closable="false" show-icon />
  <section class="channel-detail-panel" v-loading="busy">
   <el-empty v-if="!draft" description="未加载事件目录，请重新加载" />
   <template v-else>
    <el-tabs v-model="tab">
     <el-tab-pane :label="'事件定义（'+draft.definitions.length+'）'" name="definitions"/>
     <el-tab-pane :label="'平台配置（'+draft.platforms.length+'）'" name="platforms"/>
     <el-tab-pane :label="'事件映射（'+draft.mappings.length+'）'" name="mappings"/>
     <el-tab-pane label="模拟测试" name="preview"/>
    </el-tabs>
    <div v-if="tab!=='preview'" class="event-tools">
     <el-input v-model="search" clearable placeholder="搜索编码或名称" style="max-width:280px"/>
     <el-button v-if="tab==='definitions'" type="primary" plain @click="openDefinition()">新增事件</el-button>
     <el-button v-if="tab==='platforms'" type="primary" plain @click="openPlatform()">新增平台</el-button>
     <el-button v-if="tab==='mappings'" type="primary" plain @click="openMapping()">新增映射</el-button>
    </div>
    <el-table v-if="tab==='definitions'" :data="definitions" stripe>
     <el-table-column prop="name" label="名称" min-width="125"/>
     <el-table-column prop="code" label="事件编码" min-width="180"/>
     <el-table-column prop="scope" label="类型" width="95"/>
     <el-table-column prop="validationMode" label="校验模式" min-width="130"/>
     <el-table-column label="启用" width="85"><template #default="{row}"><el-switch v-model="row.enabled"/></template></el-table-column>
     <el-table-column label="操作" width="130"><template #default="{row}"><el-button link type="primary" @click="openDefinition(row)">编辑</el-button><el-button link type="danger" :disabled="builtIn(row)" @click="removeDefinition(row)">删除</el-button></template></el-table-column>
    </el-table>
    <el-table v-if="tab==='platforms'" :data="platforms" stripe>
     <el-table-column prop="name" label="平台名称" min-width="130"/><el-table-column prop="code" label="平台编码" min-width="160"/><el-table-column prop="protocol" label="协议" min-width="180"/>
     <el-table-column label="启用" width="85"><template #default="{row}"><el-switch v-model="row.enabled"/></template></el-table-column>
     <el-table-column label="操作" width="130"><template #default="{row}"><el-button link type="primary" @click="openPlatform(row)">编辑</el-button><el-button link type="danger" :disabled="builtInPlatform(row)" @click="removePlatform(row)">删除</el-button></template></el-table-column>
    </el-table>
    <el-table v-if="tab==='mappings'" :data="mappings" stripe>
     <el-table-column prop="scope" label="类型" width="85"/><el-table-column prop="eventCode" label="游戏事件" min-width="170"/><el-table-column prop="platformCode" label="平台" min-width="110"/><el-table-column prop="platformEvent" label="平台事件" min-width="170"/><el-table-column prop="version" label="版本" width="75"/>
     <el-table-column label="启用" width="85"><template #default="{row}"><el-switch v-model="row.enabled"/></template></el-table-column>
     <el-table-column label="操作" width="130"><template #default="{row}"><el-button link type="primary" @click="openMapping(row)">编辑</el-button><el-button link type="danger" @click="removeMapping(row)">删除</el-button></template></el-table-column>
    </el-table>
    <div v-if="tab==='preview'">
     <div class="event-tools"><el-select v-model="previewScope" style="width:140px"><el-option label="游戏事件" value="game"/><el-option label="区服事件" value="server"/></el-select><el-select v-model="previewPlatform" style="width:180px" placeholder="上报平台"><el-option v-for="p in draft.platforms" :key="p.code" :label="p.name+' / '+p.code" :value="p.code"/></el-select><el-checkbox v-model="previewDraft">使用当前草稿</el-checkbox><el-button type="primary" :loading="busy" @click="preview">模拟转换</el-button></div>
     <div class="event-preview"><div><h3>游戏请求 JSON</h3><el-input v-model="previewBody" type="textarea" :rows="16" spellcheck="false"/></div><div><h3>平台请求预览</h3><pre>{{previewOutput||'暂无结果'}}</pre></div></div>
     <el-alert v-if="previewError" :title="previewError" type="error" :closable="false"/>
    </div>
   </template>
  </section>
  <el-dialog v-model="editing" title="编辑事件配置" :width="editKind==='platforms' ? 'min(780px, 95vw)' : 'min(1100px, 96vw)'" :close-on-click-modal="false">
   <el-form label-width="105px">
    <template v-if="editKind==='definitions'">
     <el-form-item label="事件类型"><el-select v-model="definition.scope" :disabled="!!originalKey"><el-option label="游戏事件" value="game"/><el-option label="区服事件" value="server"/></el-select></el-form-item>
     <el-form-item label="事件编码"><el-input v-model="definition.code" :disabled="!!originalKey"/></el-form-item><el-form-item label="事件名称"><el-input v-model="definition.name"/></el-form-item>
     <el-form-item label="校验模式">{{definition.validationMode}}</el-form-item>
     <p class="muted">使用字段编辑维护嵌套参数、类型、必填、枚举、范围和条件校验；复杂规则可切换高级 JSON。title、description、examples 仅用于说明，不参与参数校验。</p>
     <el-form-item label="参数 Schema" label-width="105px"><EventSchemaEditor v-if="editing && definition.validationMode === 'schema'" v-model="jsonText" /><el-input v-else v-model="jsonText" type="textarea" :rows="8" disabled spellcheck="false"/></el-form-item>
     <el-form-item label="启用"><el-switch v-model="definition.enabled"/></el-form-item>
    </template>
    <template v-else-if="editKind==='platforms'">
     <el-form-item label="平台编码"><el-input v-model="platform.code" :disabled="!!originalKey"/></el-form-item><el-form-item label="平台名称"><el-input v-model="platform.name"/></el-form-item><el-form-item label="协议">{{platform.protocol}}</el-form-item><el-form-item label="启用"><el-switch v-model="platform.enabled"/></el-form-item>
     <p class="muted">发布后渠道应用自动读取平台选项。所有平台仍共用现有上报地址及签名协议。</p>
    </template>
    <template v-else>
     <el-form-item label="游戏事件"><el-select v-model="definitionChoice" filterable :disabled="!!originalKey"><el-option v-for="d in draft?.definitions||[]" :key="defKey(d)" :label="d.name+' / '+defKey(d)" :value="defKey(d)"/></el-select></el-form-item>
     <el-form-item label="上报平台"><el-select v-model="mapping.platformCode" :disabled="!!originalKey"><el-option v-for="p in draft?.platforms||[]" :key="p.code" :label="p.name" :value="p.code"/></el-select></el-form-item>
     <el-form-item label="平台事件"><el-input v-model="mapping.platformEvent"/></el-form-item>
     <el-form-item label="映射规则"><EventMappingEditor v-if="editing" v-model="jsonText" :sources="reusableMappings"/></el-form-item>
     <el-form-item label="启用"><el-switch v-model="mapping.enabled"/></el-form-item>
    </template>
   </el-form>
   <el-alert v-if="editorError" :title="editorError" type="error" :closable="false"/>
   <template #footer><el-button @click="editing=false">取消</el-button><el-button type="primary" @click="saveEditor">保存到草稿</el-button></template>
  </el-dialog>
 </main>
</template>

<style scoped>
.event-tools{display:flex;align-items:center;gap:12px;flex-wrap:wrap;margin:12px 0 18px}
.event-preview{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:16px;margin-bottom:16px}
.event-preview pre{white-space:pre-wrap;overflow-wrap:anywhere;min-height:300px;max-height:520px;overflow:auto;padding:12px;border:1px solid var(--el-border-color);border-radius:6px;background:var(--el-fill-color-light)}
:deep(textarea){font-family:ui-monospace,Consolas,monospace}
@media(max-width:900px){.event-preview{grid-template-columns:1fr}}
</style>
