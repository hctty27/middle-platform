<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { sdkAdminApi, apiErrorMessage } from '../../api/http'
import { registerUnsavedChecker } from '../../app/unsavedChanges'
import EventMappingEditor from './EventMappingEditor.vue'
import EventSchemaEditor from './EventSchemaEditor.vue'

type Scope = 'game' | 'server'
interface Definition { scope: Scope; code: string; name: string; aliases: string[]; validationMode: string; schema: unknown; enabled: boolean; defaultArchive: boolean }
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
const definition = ref<Definition>({ scope:'game',code:'',name:'',aliases:[],validationMode:'schema',schema:{},enabled:true,defaultArchive:false })
const platform = ref<Platform>({code:'',name:'',protocol:'legacy_openapi_v1',enabled:true})
const mapping = ref<Mapping>({scope:'game',eventCode:'',platformCode:'',platformEvent:'',rules:[],enabled:true})
const jsonText = ref('')
const definitionChoice = ref('')
const editorError = ref('')
const reusableMappings = computed(() => (draft.value?.mappings ?? []).filter(m => mapKey(m) !== originalKey.value).map(m => ({key:mapKey(m),label:m.platformCode+' / '+m.eventCode+' → '+m.platformEvent,rules:m.rules})))
function openDefinition(row?: Definition) {
  editKind.value = 'definitions'; originalKey.value = row ? defKey(row) : ''
  definition.value = row ? clone(row) : {scope:'game',code:'',name:'',aliases:[],validationMode:'schema',schema:{type:'object',additionalProperties:false,properties:{},required:[]},enabled:true,defaultArchive:false}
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

const previewEventKey=ref('')
const previewPlatformCode=ref('')
const previewDraft=ref(true)
const previewBody=ref('')
const previewBodyTouched=ref(false)
const previewOutput=ref('')
const previewError=ref('')
const previewBusy=ref(false)

const publishedCatalog = computed<Catalog | null>(() => {
  if (!baseline.value) return null
  try { return JSON.parse(baseline.value) as Catalog } catch { return null }
})
const previewCatalog = computed(() => previewDraft.value ? draft.value : publishedCatalog.value)
const previewDefinitions = computed(() => (previewCatalog.value?.definitions ?? []).filter(item => item.enabled))
const selectedPreviewDefinition = computed(() =>
  previewDefinitions.value.find(item => defKey(item) === previewEventKey.value) ?? null
)
const previewPlatforms = computed(() => {
  const catalog = previewCatalog.value
  const selected = selectedPreviewDefinition.value
  if (!catalog || !selected) return []
  return catalog.mappings
    .filter(item => item.scope === selected.scope && item.eventCode === selected.code && item.enabled)
    .map(item => {
      const platform = catalog.platforms.find(candidate => candidate.code === item.platformCode && candidate.enabled)
      return platform ? { ...platform, platformEvent: item.platformEvent } : null
    })
    .filter((item): item is Platform & { platformEvent: string } => item !== null)
})
const selectedPreviewPlatform = computed(() =>
  previewPlatforms.value.find(item => item.code === previewPlatformCode.value) ?? null
)

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}
function sampleSchemaValue(node: unknown, key = ''): unknown {
  if (!isRecord(node)) return {}
  if (Array.isArray(node.examples) && node.examples.length) return clone(node.examples[0])
  if (Array.isArray(node.enum) && node.enum.length) return clone(node.enum[0])

  if (node.type === 'object') {
    const properties = isRecord(node.properties) ? node.properties : {}
    const required = new Set(Array.isArray(node.required)
      ? node.required.filter((item): item is string => typeof item === 'string') : [])
    const result: Record<string, unknown> = {}
    for (const [childKey, childNode] of Object.entries(properties)) {
      const hasExamples = isRecord(childNode) && Array.isArray(childNode.examples) && childNode.examples.length > 0
      if (required.has(childKey) || hasExamples) result[childKey] = sampleSchemaValue(childNode, childKey)
    }

    const conditions = Array.isArray(node['x-conditions']) ? node['x-conditions'] : []
    for (const condition of conditions) {
      if (!isRecord(condition) || !isRecord(condition.when) || typeof condition.when.path !== 'string') continue
      const path = condition.when.path
      const conditionKey = path.startsWith('/')
        ? path.slice(1).replace(/~1/g, '/').replace(/~0/g, '~') : ''
      if (!conditionKey || result[conditionKey] !== condition.when.equals) continue
      const conditionalRequired = Array.isArray(condition.required) ? condition.required : []
      for (const childKey of conditionalRequired) {
        if (typeof childKey === 'string' && !(childKey in result) && childKey in properties) {
          result[childKey] = sampleSchemaValue(properties[childKey], childKey)
        }
      }
      const forbidden = Array.isArray(condition.forbidden) ? condition.forbidden : []
      for (const childKey of forbidden) if (typeof childKey === 'string') delete result[childKey]
    }
    return result
  }

  if (node.type === 'string') {
    const examples: Record<string, string> = {
      open_id: 'u1', role_id: 'r1', role_name: '测试角色',
      original_server_id: 's1', original_server_name: '一区',
      current_server_id: 'cs1', current_server_name: '当前一区',
      profession_id: 'p1', profession_name: '战士',
      family_id: 'f1', family_name: '测试帮派',
      content: '这是一条测试消息', message_id: 'msg-001',
      ip: '127.0.0.1', server_id: 's1', server_name: '一区'
    }
    return examples[key] ?? 'example'
  }
  if (node.type === 'integer') {
    const minimum = typeof node.minimum === 'number' ? node.minimum : 1
    const value = Math.max(1, minimum)
    return typeof node.maximum === 'number' ? Math.min(value, node.maximum) : value
  }
  if (node.type === 'boolean') return true
  return null
}
function createPreviewBody(item: Definition): Record<string, unknown> {
  const generated = sampleSchemaValue(item.schema)
  const ext = isRecord(generated) ? generated : {}
  const eventTime = Date.now()
  if (item.scope === 'server') {
    return {
      game_code: 'game_demo',
      region_code: 'region_demo',
      server_group_code: 'group_demo',
      event: item.code,
      event_time_ms: eventTime,
      ext
    }
  }
  return { event: item.code, event_time_ms: eventTime, ext }
}
function clearPreviewResult() {
  previewOutput.value = ''
  previewError.value = ''
}
function onPreviewEventChange() {
  const selected = selectedPreviewDefinition.value
  previewPlatformCode.value = ''
  previewBodyTouched.value = false
  previewBody.value = selected ? pretty(createPreviewBody(selected)) : ''
  clearPreviewResult()
}
function onPreviewSourceChange() {
  const selected = selectedPreviewDefinition.value
  if (!selected) {
    previewEventKey.value = ''
    previewPlatformCode.value = ''
    previewBody.value = ''
  } else {
    previewBodyTouched.value = false
    previewBody.value = pretty(createPreviewBody(selected))
    if (!previewPlatforms.value.some(item => item.code === previewPlatformCode.value)) {
      previewPlatformCode.value = ''
    }
  }
  clearPreviewResult()
}
function extractRawObjectField(source: string, field: string): string {
  const token = '"' + field + '"'
  const keyIndex = source.indexOf(token)
  if (keyIndex < 0) throw new Error('预览响应缺少 ' + field + ' 字段')
  const colonIndex = source.indexOf(':', keyIndex + token.length)
  if (colonIndex < 0) throw new Error('预览响应格式不正确')
  let start = colonIndex + 1
  while (start < source.length && /\s/.test(source[start])) start++
  if (source[start] !== '{') throw new Error('平台请求结果不是 JSON 对象')

  let depth = 0
  let inString = false
  let escaped = false
  for (let index = start; index < source.length; index++) {
    const char = source[index]
    if (inString) {
      if (escaped) escaped = false
      else if (char === '\\') escaped = true
      else if (char === '"') inString = false
      continue
    }
    if (char === '"') inString = true
    else if (char === '{') depth++
    else if (char === '}') {
      depth--
      if (depth === 0) return source.slice(start, index + 1)
    }
  }
  throw new Error('平台请求 JSON 不完整')
}
function formatJsonPreservingNumbers(source: string, indentSize = 2): string {
  let index = 0
  const indent = (depth: number) => ' '.repeat(depth * indentSize)
  const skipWhitespace = () => {
    while (index < source.length && (source[index] === ' ' || source[index] === '\n' || source[index] === '\r' || source[index] === '\t')) {
      index++
    }
  }
  const readStringToken = (): string => {
    const start = index
    if (source[index] !== '"') throw new Error('JSON 字符串格式不正确')
    index++
    while (index < source.length) {
      const char = source[index]
      if (char === '\\') {
        index += 2
        continue
      }
      index++
      if (char === '"') return source.slice(start, index)
    }
    throw new Error('JSON 字符串未闭合')
  }
  const parseValue = (depth: number): string => {
    skipWhitespace()
    const char = source[index]

    if (char === '{') {
      index++
      skipWhitespace()
      if (source[index] === '}') {
        index++
        return '{}'
      }
      const entries: string[] = []
      while (index < source.length) {
        skipWhitespace()
        const key = readStringToken()
        skipWhitespace()
        if (source[index] !== ':') throw new Error('JSON 对象缺少冒号')
        index++
        const value = parseValue(depth + 1)
        entries.push(indent(depth + 1) + key + ': ' + value)
        skipWhitespace()
        if (source[index] === ',') {
          index++
          continue
        }
        if (source[index] === '}') {
          index++
          break
        }
        throw new Error('JSON 对象分隔符不正确')
      }
      return '{\n' + entries.join(',\n') + '\n' + indent(depth) + '}'
    }

    if (char === '[') {
      index++
      skipWhitespace()
      if (source[index] === ']') {
        index++
        return '[]'
      }
      const entries: string[] = []
      while (index < source.length) {
        const value = parseValue(depth + 1)
        entries.push(indent(depth + 1) + value)
        skipWhitespace()
        if (source[index] === ',') {
          index++
          continue
        }
        if (source[index] === ']') {
          index++
          break
        }
        throw new Error('JSON 数组分隔符不正确')
      }
      return '[\n' + entries.join(',\n') + '\n' + indent(depth) + ']'
    }

    if (char === '"') return readStringToken()

    const start = index
    while (index < source.length) {
      const current = source[index]
      if (current === ',' || current === ']' || current === '}' || current === ' ' || current === '\n' || current === '\r' || current === '\t') break
      index++
    }
    if (index === start) throw new Error('JSON 值格式不正确')
    return source.slice(start, index)
  }

  const formatted = parseValue(0)
  skipWhitespace()
  if (index !== source.length) throw new Error('JSON 存在多余内容')
  return formatted
}

function previewFailureMessage(error: unknown): string {
  const responseData = (error as { response?: { data?: unknown } } | null)?.response?.data
  if (typeof responseData === 'string') {
    try {
      const payload: unknown = JSON.parse(responseData)
      if (isRecord(payload) && typeof payload.message === 'string') return payload.message
    } catch { /* Keep the standard HTTP error message. */ }
  }
  return apiErrorMessage(error, '事件预览失败')
}
async function copyPreview(value: string) {
  if (!value) return
  try {
    await navigator.clipboard.writeText(value)
    ElMessage.success('JSON 已复制')
  } catch {
    ElMessage.warning('复制失败，请手动选择文本复制')
  }
}
let previewTimer: ReturnType<typeof setTimeout> | undefined
let previewRevision = 0
function schedulePreview() {
  if (previewTimer !== undefined) clearTimeout(previewTimer)
  previewRevision++
  if (!selectedPreviewDefinition.value || !selectedPreviewPlatform.value) {
    clearPreviewResult()
    return
  }
  const revision = previewRevision
  previewTimer = setTimeout(() => {
    previewTimer = undefined
    void preview(revision)
  }, 350)
}
watch(previewBody, schedulePreview)
watch(previewPlatformCode, schedulePreview)
watch(previewDefinitions, items => {
  if (previewEventKey.value && !items.some(item => defKey(item) === previewEventKey.value)) {
    previewEventKey.value = ''
    previewPlatformCode.value = ''
    previewBody.value = ''
    clearPreviewResult()
  }
})
watch(previewPlatforms, items => {
  if (previewPlatformCode.value && !items.some(item => item.code === previewPlatformCode.value)) {
    previewPlatformCode.value = ''
    clearPreviewResult()
  }
})
watch(() => selectedPreviewDefinition.value?.schema, () => {
  const selected = selectedPreviewDefinition.value
  if (selected && !previewBodyTouched.value) previewBody.value = pretty(createPreviewBody(selected))
}, { deep: true })
watch(() => previewDraft.value ? draft.value : null, () => {
  if (selectedPreviewDefinition.value && selectedPreviewPlatform.value) schedulePreview()
}, { deep: true })
watch(busy, value => { if (!value) schedulePreview() })

async function preview(expectedRevision?: number) {
  const selected = selectedPreviewDefinition.value
  const platform = selectedPreviewPlatform.value
  if (!draft.value || !selected || !platform || busy.value || previewBusy.value) return
  if (expectedRevision !== undefined && expectedRevision !== previewRevision) return
  if (previewTimer !== undefined) {
    clearTimeout(previewTimer)
    previewTimer = undefined
  }
  const requestRevision = previewRevision
  clearPreviewResult()

  try {
    const parsed: unknown = JSON.parse(previewBody.value)
    if (!isRecord(parsed)) throw new Error('游戏请求必须是 JSON 对象')
    if (parsed.event !== selected.code) throw new Error('JSON 中 event 必须与所选事件一致')
  } catch (error) {
    previewError.value = error instanceof Error ? error.message : '游戏请求 JSON 格式不正确'
    return
  }

  // Keep the original body bytes so large int64 values are not rounded by JavaScript.
  const header = JSON.stringify({
    scope: selected.scope,
    platformCode: platform.code,
    ...(previewDraft.value ? { catalog: draft.value } : {})
  })
  const body = header.slice(0, -1) + ',"body":' + previewBody.value.trim() + '}'
  previewBusy.value = true
  try {
    const response = await sdkAdminApi.post(path + '/preview', body, {
      responseType: 'text',
      transformResponse: [(data: unknown) => data]
    })
    const rawResponse = typeof response.data === 'string' ? response.data : pretty(response.data)
    const output = extractRawObjectField(rawResponse, 'body')
    JSON.parse(output)
    const formattedOutput = formatJsonPreservingNumbers(output)
    if (requestRevision === previewRevision) previewOutput.value = formattedOutput
  } catch (error) {
    if (requestRevision === previewRevision) {
      previewOutput.value = ''
      previewError.value = previewFailureMessage(error)
    }
  } finally {
    previewBusy.value = false
    if (requestRevision !== previewRevision && selectedPreviewDefinition.value && selectedPreviewPlatform.value) {
      schedulePreview()
    }
  }
}
onUnmounted(() => {
  if (previewTimer !== undefined) clearTimeout(previewTimer)
})
onMounted(()=>void reload())
</script>

<template>
 <main class="mp-page">
  <div class="mp-page-header">
   <div><h1>事件管理</h1><p>全局事件定义、上报平台与字段映射。不受顶部当前游戏选择影响。</p></div>
   <div class="panel-actions"><el-tag v-if="dirty" type="warning">未发布</el-tag><el-button :disabled="busy" @click="reload">重新加载</el-button><el-button type="primary" :loading="busy" :disabled="!dirty" @click="publish">发布配置</el-button></div>
  </div>
  <el-alert title="修改先保存在页面草稿中。可在事件预览中查看游戏请求和平台转换结果；不会真实发送平台请求。" type="info" :closable="false" show-icon style="margin-bottom: 14px" />
  <section class="mp-surface mp-surface--padded mp-table-panel" v-loading="busy">
   <el-empty v-if="!draft" description="未加载事件目录，请重新加载" />
   <template v-else>
    <el-tabs v-model="tab">
     <el-tab-pane :label="'事件定义（'+draft.definitions.length+'）'" name="definitions"/>
     <el-tab-pane :label="'平台配置（'+draft.platforms.length+'）'" name="platforms"/>
     <el-tab-pane :label="'事件映射（'+draft.mappings.length+'）'" name="mappings"/>
     <el-tab-pane label="事件预览" name="preview"/>
    </el-tabs>
    <div v-if="tab!=='preview'" class="event-tools">
     <el-input v-model="search" clearable placeholder="搜索编码或名称" style="max-width:280px"/>
     <el-button v-if="tab==='definitions'" type="primary" plain @click="openDefinition()">新增事件</el-button>
     <el-button v-if="tab==='platforms'" type="primary" plain @click="openPlatform()">新增平台</el-button>
     <el-button v-if="tab==='mappings'" type="primary" plain @click="openMapping()">新增映射</el-button>
    </div>
    <el-table height="100%" v-if="tab==='definitions'" :data="definitions" stripe>
     <el-table-column prop="name" label="名称" min-width="125"/>
     <el-table-column label="事件编码" min-width="180"><template #default="{row}"><span class="mp-code">{{row.code}}</span></template></el-table-column>
     <el-table-column label="类型" width="95"><template #default="{row}"><el-tag size="small" effect="plain">{{row.scope==='server'?'区服':'游戏'}}</el-tag></template></el-table-column>
     <el-table-column prop="validationMode" label="校验模式" min-width="130"/>
     <el-table-column label="启用" width="85"><template #default="{row}"><el-switch v-model="row.enabled"/></template></el-table-column>
     <el-table-column label="默认保存" width="100"><template #default="{row}"><el-switch v-model="row.defaultArchive"/></template></el-table-column>
     <el-table-column label="操作" width="130"><template #default="{row}"><el-button link type="primary" @click="openDefinition(row)">编辑</el-button><el-button link type="danger" :disabled="builtIn(row)" @click="removeDefinition(row)">删除</el-button></template></el-table-column>
    </el-table>
    <el-table height="100%" v-if="tab==='platforms'" :data="platforms" stripe>
     <el-table-column prop="name" label="平台名称" min-width="130"/><el-table-column label="平台编码" min-width="160"><template #default="{row}"><span class="mp-code">{{row.code}}</span></template></el-table-column><el-table-column label="协议" min-width="180"><template #default="{row}"><span class="mp-mono">{{row.protocol}}</span></template></el-table-column>
     <el-table-column label="启用" width="85"><template #default="{row}"><el-switch v-model="row.enabled"/></template></el-table-column>
     <el-table-column label="操作" width="130"><template #default="{row}"><el-button link type="primary" @click="openPlatform(row)">编辑</el-button><el-button link type="danger" :disabled="builtInPlatform(row)" @click="removePlatform(row)">删除</el-button></template></el-table-column>
    </el-table>
    <el-table height="100%" v-if="tab==='mappings'" :data="mappings" stripe>
     <el-table-column label="类型" width="85"><template #default="{row}"><el-tag size="small" effect="plain">{{row.scope==='server'?'区服':'游戏'}}</el-tag></template></el-table-column><el-table-column label="游戏事件" min-width="170"><template #default="{row}"><span class="mp-code">{{row.eventCode}}</span></template></el-table-column><el-table-column prop="platformCode" label="平台" min-width="110"/><el-table-column label="平台事件" min-width="170"><template #default="{row}"><span class="mp-code">{{row.platformEvent}}</span></template></el-table-column><el-table-column prop="version" label="版本" width="75"/>
     <el-table-column label="启用" width="85"><template #default="{row}"><el-switch v-model="row.enabled"/></template></el-table-column>
     <el-table-column label="操作" width="130"><template #default="{row}"><el-button link type="primary" @click="openMapping(row)">编辑</el-button><el-button link type="danger" @click="removeMapping(row)">删除</el-button></template></el-table-column>
    </el-table>
    <div v-if="tab==='preview'" class="mp-panel-scroll">
     <div class="event-tools">
      <div class="preview-select">
       <span>事件类型</span>
       <el-select v-model="previewEventKey" clearable filterable placeholder="选择事件类型" style="width:260px" @change="onPreviewEventChange">
        <el-option v-for="item in previewDefinitions" :key="defKey(item)" :label="(item.scope==='game'?'游戏事件':'区服事件')+' / '+item.name+' / '+item.code" :value="defKey(item)"/>
       </el-select>
      </div>
      <div class="preview-select">
       <span>平台类型</span>
       <el-select v-model="previewPlatformCode" clearable filterable placeholder="选择平台类型" style="width:220px" :disabled="!selectedPreviewDefinition || !previewPlatforms.length">
        <el-option v-for="item in previewPlatforms" :key="item.code" :label="item.name+' / '+item.code" :value="item.code"/>
       </el-select>
      </div>
      <el-checkbox v-model="previewDraft" @change="onPreviewSourceChange">使用当前草稿</el-checkbox>
      <el-button type="primary" plain :loading="previewBusy" :disabled="!selectedPreviewDefinition || !selectedPreviewPlatform" @click="preview()">刷新预览</el-button>
      <el-text v-if="selectedPreviewDefinition && !previewPlatforms.length" type="warning" size="small">该事件暂无启用的平台映射</el-text>
     </div>
     <div class="event-preview">
      <div class="event-preview-pane">
       <div class="event-preview-heading">
        <div><h3>游戏请求 JSON</h3><span v-if="selectedPreviewDefinition" class="preview-subtitle">{{selectedPreviewDefinition.name}} / {{selectedPreviewDefinition.code}}</span></div>
        <div class="panel-actions"><el-tag size="small">可编辑</el-tag><el-button link :disabled="!previewBody" @click="copyPreview(previewBody)">复制</el-button></div>
       </div>
       <el-input v-model="previewBody" type="textarea" :rows="22" resize="none" spellcheck="false" autocomplete="off"
                 :readonly="!selectedPreviewDefinition" :placeholder="selectedPreviewDefinition?'可直接编辑游戏请求 JSON，修改后自动更新右侧预览':'请选择事件类型，自动生成游戏请求 JSON'"
                 @input="previewBodyTouched=true"/>
      </div>
      <div class="event-preview-pane">
       <div class="event-preview-heading">
        <div><h3>平台请求 JSON</h3><span v-if="selectedPreviewPlatform" class="preview-subtitle">{{selectedPreviewPlatform.name}} / {{selectedPreviewPlatform.platformEvent}}</span></div>
        <div class="panel-actions">
         <el-tag v-if="previewBusy" size="small" type="info">转换中</el-tag>
         <el-tag v-else-if="previewOutput" size="small" type="success">转换成功</el-tag>
         <el-tag v-else-if="previewError" size="small" type="danger">转换失败</el-tag>
         <el-button link :disabled="!previewOutput" @click="copyPreview(previewOutput)">复制</el-button>
        </div>
       </div>
       <el-input :model-value="previewOutput" type="textarea" :rows="22" resize="none" spellcheck="false" readonly
                 :placeholder="!selectedPreviewDefinition?'请选择事件类型':!selectedPreviewPlatform?'请选择平台类型，查看该事件的平台请求 JSON':'等待转换结果...'"/>
      </div>
     </div>
     <el-alert v-if="previewError" :title="previewError" type="error" :closable="false"/>
     <el-alert v-else-if="selectedPreviewDefinition" title="事件预览只执行参数校验和字段映射，不会真实发送平台请求。" type="info" :closable="false" show-icon/>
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
     <el-form-item label="默认保存"><el-switch v-model="definition.defaultArchive"/><span class="muted">仅影响新建渠道包的初始选择</span></el-form-item>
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
.event-tools{display:flex;align-items:flex-end;gap:14px;flex-wrap:wrap;margin:12px 0 18px}
.preview-select{display:flex;flex-direction:column;gap:5px}
.preview-select>span{font-size:12px;color:var(--el-text-color-secondary)}
.event-preview{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:16px;margin-bottom:16px}
.event-preview-pane{min-width:0}
.event-preview-heading{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:10px;min-height:34px}
.event-preview-heading h3{margin:0;font-size:15px;font-weight:600}
.preview-subtitle{display:block;margin-top:3px;color:var(--mp-ink-muted);font-size:12px}
.event-preview-pane :deep(.el-textarea__inner){min-height:420px!important;height:420px;resize:none;padding:14px;font-family:var(--mp-font-mono);font-size:12.5px;line-height:1.65;background:var(--mp-surface-subtle)}
:deep(textarea){font-family:var(--mp-font-mono)}
@media(max-width:900px){.event-preview{grid-template-columns:1fr}.event-preview-pane :deep(.el-textarea__inner){height:340px;min-height:340px!important}}
</style>
