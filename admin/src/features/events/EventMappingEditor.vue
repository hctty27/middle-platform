<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'

interface Source { key: string; label: string; rules: unknown }
interface Rule { from: string; to: string; transform?: string; required?: boolean; omitEmpty?: boolean; default?: unknown; when?: {path:string;equals:unknown}; values?: Record<string,unknown> }
interface Row {
 id: number; from: string; to: string; transform: string; required: boolean; omitEmpty: boolean;
 defaultText: string; conditionPath: string; conditionValue: string; enumText: string
}
const props = defineProps<{modelValue:string;sources:Source[]}>()
const emit = defineEmits<{'update:modelValue':[value:string]}>()
const mode = ref<'form'|'json'>('form')
const rows = ref<Row[]>([])
const error = ref('')
const sourceKey = ref('')
const selectedTargets = ref<string[]>([])
let nextId = 0
let lastEmitted = ''
const transforms = [
 {label:'直接映射',value:''},{label:'毫秒 → 秒',value:'unix_ms_to_sec'},
 {label:'整数 → 字符串',value:'int64_to_string'},{label:'分 → 元字符串',value:'cents_to_yuan_string'},
 {label:'枚举映射',value:'enum_mapping'}
]
const allowedKeys = new Set(['from','to','transform','required','omitEmpty','default','when','values'])
function object(x:unknown): x is Record<string,unknown> {return x!==null && typeof x==='object' && !Array.isArray(x)}
function safeJSON(text:string):unknown {
 const result:unknown=JSON.parse(text)
 function check(x:unknown):void{
  if(typeof x==='number'&&(!Number.isFinite(x)||Number.isInteger(x)&&!Number.isSafeInteger(x)))throw new Error('数值超出浏览器安全范围')
  if(x!==null&&typeof x==='object')Object.values(x).forEach(check)
 }
 check(result);return result
}
const pretty=(x:unknown)=>JSON.stringify(x,null,2)
const scalar=(x:unknown)=>typeof x==='string'||typeof x==='number'||typeof x==='boolean'
function readRules(value:unknown):Rule[]{
 if(!Array.isArray(value))throw new Error('映射必须为数组')
 for(const r of value){
  if(!object(r)||Object.keys(r).some(k=>!allowedKeys.has(k))||typeof r.from!=='string'||typeof r.to!=='string')throw new Error('规则结构不支持，请在 JSON 模式编辑')
  if(r.transform!==undefined&&!transforms.some(t=>t.value===r.transform))throw new Error('未知转换器')
  for(const k of ['required','omitEmpty'])if(r[k]!==undefined&&typeof r[k]!=='boolean')throw new Error('开关必须是布尔值')
  if(r.when!==undefined&&(!object(r.when)||Object.keys(r.when).length!==2||typeof r.when.path!=='string'||!scalar(r.when.equals)))throw new Error('条件必须包含 path 与标量 equals')
  if(r.values!==undefined&&(!object(r.values)||Object.values(r.values).some(x=>!scalar(x))))throw new Error('枚举值必须为 JSON 标量')
  if(r.values!==undefined&&r.transform!=='enum_mapping')throw new Error('枚举值只适用于枚举转换')
 }
 return value as Rule[]
}
function toRow(r:Rule):Row{
 return {id:++nextId,from:r.from,to:r.to,transform:r.transform??'',required:r.required??false,omitEmpty:r.omitEmpty??false,
 defaultText:r.default===undefined?'':pretty(r.default),conditionPath:r.when?.path??'',conditionValue:r.when===undefined?'':pretty(r.when.equals),enumText:r.values===undefined?'':pretty(r.values)}
}
function initialize(text:string){
 try{rows.value=readRules(safeJSON(text)).map(toRow);error.value=''}
 catch(e){mode.value='json';error.value=e instanceof Error?e.message:'规则无法转换'}
}
watch(()=>props.modelValue,text=>{if(text!==lastEmitted&&mode.value==='form')initialize(text)},{immediate:true})
function toRule(r:Row):Rule{
 const rule:Rule={from:r.from,to:r.to}
 if(r.transform)rule.transform=r.transform
 if(r.required)rule.required=true
 if(r.omitEmpty)rule.omitEmpty=true
 if(r.defaultText.trim())rule.default=safeJSON(r.defaultText)
 if(r.conditionPath.trim()||r.conditionValue.trim()){
  const equals=safeJSON(r.conditionValue)
  if(!r.conditionPath.trim()||!scalar(equals))throw new Error('条件需要路径和 JSON 标量')
  rule.when={path:r.conditionPath,equals}
 }
 if(r.transform==='enum_mapping'){
  const values=safeJSON(r.enumText)
  if(!object(values)||!Object.keys(values).length||Object.values(values).some(x=>!scalar(x)))throw new Error('枚举需要非空 JSON 对象，值必须是标量')
  rule.values=values
 }
 return rule
}
function sync(){
 try{
  lastEmitted=pretty(rows.value.map(toRule))
  error.value='';emit('update:modelValue',lastEmitted)
 }catch(e){
  error.value=e instanceof Error?e.message:'规则不合法'
  // Block the parent save on invalid partial form input rather than retaining stale JSON.
  lastEmitted='';emit('update:modelValue','')
 }
}
function switchMode(next: 'form'|'json'){
 if(next===mode.value)return
 if(next==='form'){
  try{rows.value=readRules(safeJSON(props.modelValue)).map(toRow);error.value='';mode.value=next}
  catch(e){error.value=e instanceof Error?e.message:'规则不合法'}
 }else{
  if(error.value){ElMessage.warning('请先修正表单中的错误');return}
  mode.value=next
 }
}
function add(){rows.value.push(toRow({from:'/ext/',to:'/ext/'}));sync()}
function remove(index:number){rows.value.splice(index,1);sync()}
function changeTransform(r:Row,value:string){
 r.transform=value
 if(value==='enum_mapping'&&!r.enumText)r.enumText='{"example":"1"}'
 sync()
}
function updateRaw(value:string){lastEmitted=value;error.value='';emit('update:modelValue',value)}
const reusable = computed(()=>{
 const source=props.sources.find(s=>s.key===sourceKey.value)
 if(!source)return []
 try{return readRules(source.rules)}catch{return []}
})
watch(sourceKey,()=>{selectedTargets.value=[]})
function importRules(){
 const rules=reusable.value.filter(r=>selectedTargets.value.includes(r.to))
 if(!rules.length)return
 if(rows.value.length+rules.length>256){ElMessage.warning('规则总数不能超过 256');return}
 const conflict=rules.find(r=>rows.value.some(x=>x.to===r.to||x.to.startsWith(r.to+'/')||r.to.startsWith(x.to+'/')))
 if(conflict){ElMessage.warning('目标字段冲突：'+conflict.to+'，请先处理现有规则');return}
 rows.value.push(...rules.map(toRow));sync();selectedTargets.value=[]
}
</script>

<template>
 <div class="mapping-editor">
  <div class="toolbar">
   <el-button-group><el-button :type="mode==='form'?'primary':'default'" @click="switchMode('form')">字段编辑</el-button><el-button :type="mode==='json'?'primary':'default'" @click="switchMode('json')">高级 JSON</el-button></el-button-group>
   <el-button v-if="mode==='form'" :disabled="rows.length>=256" @click="add">新增字段</el-button>
  </div>
  <template v-if="mode==='form'">
   <div class="reuse">
    <el-select v-model="sourceKey" filterable clearable placeholder="从已有映射复用字段" style="width:100%"><el-option v-for="s in sources" :key="s.key" :label="s.label" :value="s.key"/></el-select>
    <el-select v-model="selectedTargets" multiple filterable collapse-tags :disabled="!reusable.length" placeholder="选择要复制的目标字段" style="width:100%"><el-option v-for="r in reusable" :key="r.to" :label="r.from+' → '+r.to" :value="r.to"/></el-select>
    <el-button :disabled="!selectedTargets.length" @click="importRules">复制选中字段</el-button>
   </div>
   <p class="muted">复制后各事件独立维护，不会联动修改其他事件。路径使用 JSON Pointer，例如 /ext/role/role_id。</p>
   <el-empty v-if="!rows.length" description="暂无字段，请新增或复用已有规则" :image-size="60"/>
   <section v-for="(r,i) in rows" :key="r.id" class="rule">
    <div class="rule-header"><strong>字段 {{i+1}}</strong><el-checkbox v-model="r.required" @change="sync">必填</el-checkbox><el-checkbox v-model="r.omitEmpty" @change="sync">省略空字符串</el-checkbox><el-button link type="danger" @click="remove(i)">删除</el-button></div>
    <div class="rule-grid">
     <label>来源路径<el-input v-model="r.from" placeholder="/ext/role/role_id" @input="sync"/></label>
     <label>目标路径<el-input v-model="r.to" placeholder="/ext/roleId" @input="sync"/></label>
     <label>转换规则<el-select :model-value="r.transform" style="width:100%" @update:model-value="(v:string)=>changeTransform(r,v)"><el-option v-for="t in transforms" :key="t.value" :label="t.label" :value="t.value"/></el-select></label>
     <label>默认值（JSON，可留空）<el-input v-model="r.defaultText" placeholder='1 或 "default"' @input="sync"/></label>
     <label>条件路径（可留空）<el-input v-model="r.conditionPath" placeholder="/ext/chat_type" @input="sync"/></label>
     <label>条件等于（JSON 标量）<el-input v-model="r.conditionValue" placeholder='"private"' @input="sync"/></label>
     <label v-if="r.transform==='enum_mapping'" class="wide">枚举映射（JSON 对象）<el-input v-model="r.enumText" type="textarea" :rows="3" @input="sync"/></label>
    </div>
   </section>
  </template>
  <el-input v-else :model-value="modelValue" type="textarea" :rows="16" spellcheck="false" @update:model-value="updateRaw"/>
  <el-alert v-if="error" :title="error" type="error" :closable="false"/>
 </div>
</template>

<style scoped>
.mapping-editor{width:100%;min-width:0}
.toolbar,.rule-header,.reuse{display:flex;align-items:center;gap:10px;flex-wrap:wrap;margin-bottom:12px}
.reuse{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr) auto}
.rule{border:1px solid var(--el-border-color);border-radius:6px;padding:12px;margin:10px 0}
.rule-header strong{margin-right:auto}
.rule-grid{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:8px 12px}
.rule-grid label{display:flex;flex-direction:column;font-size:12px;line-height:1.8}
.wide{grid-column:1/-1}
@media(max-width:750px){.rule-grid,.reuse{grid-template-columns:1fr}}
</style>
