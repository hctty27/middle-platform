<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import EventSchemaField from './EventSchemaField.vue'
import type { SchemaCondition, SchemaNode } from './eventSchemaTypes'

const props = defineProps<{ modelValue: string }>()
const emit = defineEmits<{ 'update:modelValue': [value: string] }>()
type SchemaDocument = SchemaNode & { type: 'object'; properties: Record<string, SchemaNode> }

const mode = ref<'form' | 'json'>('form')
const schema = ref<SchemaDocument>(emptySchema())
const newPropertyKey = ref('')
const rootError = ref('')
const examplesText = ref('')
const examplesError = ref('')
const invalidPaths = ref(new Set<string>())
const conditionDrafts = ref<Record<number, string>>({})
const conditionKeys = computed(() => Object.keys(schema.value.properties ?? {}))
let lastEmitted = ''

function emptySchema(): SchemaDocument {
  return { type: 'object', additionalProperties: false, properties: {}, required: [] }
}
function pretty(value: unknown) {
  return JSON.stringify(value, null, 2)
}
function isObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}
function validNode(value: unknown, depth = 0): value is SchemaNode {
  if (!isObject(value) || depth > 8 || !['object', 'string', 'integer', 'boolean'].includes(String(value.type))) return false
  if (value.title !== undefined && typeof value.title !== 'string') return false
  if (value.description !== undefined && typeof value.description !== 'string') return false
  if (value.examples !== undefined && !Array.isArray(value.examples)) return false
  if (value.enum !== undefined && !Array.isArray(value.enum)) return false
  if (value.type === 'object') {
    if (!isObject(value.properties) || value.additionalProperties !== false) return false
    if (value.required !== undefined && (!Array.isArray(value.required) || value.required.some(item => typeof item !== 'string'))) return false
    if (value['x-conditions'] !== undefined) {
      if (!Array.isArray(value['x-conditions'])) return false
      for (const condition of value['x-conditions']) {
        if (!isObject(condition) || !isObject(condition.when) || typeof condition.when.path !== 'string') return false
        const equals = condition.when.equals
        if (typeof equals !== 'string' && typeof equals !== 'number' && typeof equals !== 'boolean') return false
        for (const key of ['required', 'forbidden']) {
          const list = condition[key]
          if (list !== undefined && (!Array.isArray(list) || list.some(item => typeof item !== 'string'))) return false
        }
      }
    }
    return Object.values(value.properties).every(child => validNode(child, depth + 1))
  }
  return true
}
function load(text: string) {
  try {
    const value: unknown = JSON.parse(text)
    if (!validNode(value) || value.type !== 'object' || !isObject(value.properties)) {
      throw new Error('Schema 必须使用 object、string、integer、boolean 类型，并为每个 object 明确设置 properties 和 additionalProperties=false')
    }
    schema.value = value as SchemaDocument
    schema.value.required ??= []
    examplesText.value = schema.value.examples === undefined ? '' : pretty(schema.value.examples)
    invalidPaths.value = new Set()
    conditionDrafts.value = {}
    rootError.value = ''
    mode.value = 'form'
  } catch (error) {
    mode.value = 'json'
    rootError.value = error instanceof Error ? error.message : 'Schema JSON 不合法'
  }
}
watch(() => props.modelValue, text => {
  if (text === lastEmitted || mode.value === 'json') return
  load(text)
}, { immediate: true })

function hasInvalidConditions(): boolean {
  return conditions().some((condition, index) => conditionError(condition, index) !== '')
}
function sync() {
  if (invalidPaths.value.size || hasInvalidConditions()) {
    lastEmitted = ''
    emit('update:modelValue', '')
    return
  }
  lastEmitted = pretty(schema.value)
  emit('update:modelValue', lastEmitted)
}
function setInvalid(path: string, invalid: boolean) {
  const next = new Set(invalidPaths.value)
  if (invalid) next.add(path)
  else {
    for (const item of next) {
      if (item === path || item.startsWith(path + '/')) next.delete(item)
    }
  }
  invalidPaths.value = next
  sync()
}
function addProperty() {
  const key = newPropertyKey.value.trim()
  if (!key || key.length > 128) {
    rootError.value = '字段名不能为空且不能超过 128 个字符'
    return
  }
  if (Object.prototype.hasOwnProperty.call(schema.value.properties, key)) {
    rootError.value = '字段已经存在'
    return
  }
  schema.value.properties[key] = { type: 'string' }
  schema.value.required ??= []
  newPropertyKey.value = ''
  rootError.value = ''
  sync()
}
function removeProperty(key: string) {
  const childPath = '/' + key.replace(/~/g, '~0').replace(/\//g, '~1')
  setInvalid(childPath, false)
  delete schema.value.properties[key]
  schema.value.required = (schema.value.required ?? []).filter(item => item !== key)
  schema.value['x-conditions'] = (schema.value['x-conditions'] ?? []).filter(condition => {
    const path = condition.when.path.slice(1).replace(/~1/g, '/').replace(/~0/g, '~')
    return path !== key
  })
  conditionDrafts.value = {}
  sync()
}
function setRootRequired(key: string, required: boolean) {
  const next = new Set(schema.value.required ?? [])
  if (required) next.add(key)
  else next.delete(key)
  schema.value.required = [...next]
  sync()
}
function updateRootExamples(value: string) {
  examplesText.value = value
  if (!value.trim()) {
    delete schema.value.examples
    examplesError.value = ''
    setInvalid('$root-examples', false)
    return
  }
  try {
    const parsed: unknown = JSON.parse(value)
    if (!Array.isArray(parsed)) throw new Error()
    schema.value.examples = parsed
    examplesError.value = ''
    setInvalid('$root-examples', false)
  } catch {
    examplesError.value = '示例必须是合法的 JSON 数组'
    setInvalid('$root-examples', true)
  }
}
function conditions(): SchemaCondition[] {
  return schema.value['x-conditions'] ?? []
}
function addCondition() {
  const first = conditionKeys.value.find(key => schema.value.properties[key]?.type !== 'object') ?? ''
  const candidate = first ? schema.value.properties[first].enum?.[0] : undefined
  const value = typeof candidate === 'string' || typeof candidate === 'number' || typeof candidate === 'boolean' ? candidate : ''
  schema.value['x-conditions'] ??= []
  schema.value['x-conditions'].push({ when: { path: first ? '/' + first.replace(/~/g, '~0').replace(/\//g, '~1') : '', equals: value }, required: [], forbidden: [] })
  sync()
}
function removeCondition(index: number) {
  schema.value['x-conditions']?.splice(index, 1)
  conditionDrafts.value = {}
  sync()
}
function conditionEqualsText(index: number, condition: SchemaCondition) {
  return conditionDrafts.value[index] ?? JSON.stringify(condition.when.equals)
}
function updateConditionEquals(index: number, condition: SchemaCondition, value: string) {
  conditionDrafts.value = { ...conditionDrafts.value, [index]: value }
  try {
    const parsed: unknown = JSON.parse(value)
    if (typeof parsed !== 'string' && typeof parsed !== 'number' && typeof parsed !== 'boolean') throw new Error()
    condition.when.equals = parsed
  } catch {
    // Keep the invalid draft visible and block saving until it is corrected.
  }
  sync()
}
function setConditionKeys(index: number, kind: 'required' | 'forbidden', value: unknown) {
  const condition = conditions()[index]
  if (!condition) return
  condition[kind] = Array.isArray(value) ? value.map(String) : []
  sync()
}
function conditionError(condition: SchemaCondition, index: number) {
  const path = condition.when?.path ?? ''
  const key = path.startsWith('/') ? path.slice(1).replace(/~1/g, '/').replace(/~0/g, '~') : ''
  const draft = conditionDrafts.value[index]
  let equals = condition.when?.equals
  if (draft !== undefined) {
    try { equals = JSON.parse(draft) } catch { return '条件值必须是合法的 JSON 标量' }
  }
  if (!path.startsWith('/') || path.slice(1).includes('/') || /~(?![01])/.test(path) || !key || !Object.prototype.hasOwnProperty.call(schema.value.properties, key)) return '条件路径必须指向当前对象的一个直接参数，例如 /chat_type'
  if (schema.value.properties[key].type === 'object') return '条件路径必须指向字符串、整数或布尔值参数'
  if (typeof equals !== 'string' && typeof equals !== 'number' && typeof equals !== 'boolean') return '条件值只能是字符串、整数或布尔值'
  if ((condition.required ?? []).some(item => (condition.forbidden ?? []).includes(item))) return '同一个字段不能同时设置为必填和禁止'
  return ''
}
function updateRaw(value: string) {
  lastEmitted = value
  emit('update:modelValue', value)
}
function switchMode(next: 'form' | 'json') {
  if (next === mode.value) return
  if (next === 'form') {
    load(props.modelValue)
    if (mode.value === 'json' && rootError.value) return
    sync()
  } else {
    mode.value = 'json'
    rootError.value = ''
  }
}
</script>

<template>
  <div class="schema-editor">
    <div class="schema-toolbar">
      <el-button-group>
        <el-button :type="mode === 'form' ? 'primary' : 'default'" @click="switchMode('form')">字段编辑</el-button>
        <el-button :type="mode === 'json' ? 'primary' : 'default'" @click="switchMode('json')">高级 JSON</el-button>
      </el-button-group>
      <el-tag v-if="mode === 'form'" size="small" type="success">可视化 Schema</el-tag>
    </div>

    <template v-if="mode === 'form'">
      <div class="schema-meta">
        <label>事件参数说明
          <el-input v-model="schema.title" placeholder="例如：角色登录参数" @input="sync" />
        </label>
        <label>整体描述
          <el-input v-model="schema.description" type="textarea" :rows="2" placeholder="描述该事件 ext 中参数的整体含义" @input="sync" />
        </label>
        <label>整体示例（JSON 数组，可选）
          <el-input :model-value="examplesText" type="textarea" :rows="2" placeholder='例如：[{"role_id":"r1001"}]' @update:model-value="updateRootExamples" />
        </label>
        <el-alert v-if="examplesError" :title="examplesError" type="error" :closable="false" />
      </div>

      <div class="schema-root-heading">
        <strong>ext 参数</strong>
        <el-tag size="small">object</el-tag>
        <el-tag size="small" type="info">禁止未定义字段</el-tag>
        <el-tag size="small" type="warning">必填 {{ (schema.required ?? []).length }} 项</el-tag>
      </div>
      <EventSchemaField
        v-for="[key, node] in Object.entries(schema.properties)"
        :key="key"
        :name="key"
        :path="'/' + key.replace(/~/g, '~0').replace(/\//g, '~1')"
        :node="node"
        :required="(schema.required ?? []).includes(key)"
        :depth="0"
        @required-change="setRootRequired(key, $event)"
        @invalid-change="setInvalid"
        @remove="removeProperty(key)"
        @changed="sync"
      />
      <div class="add-property">
        <el-input v-model="newPropertyKey" placeholder="输入参数 Key，例如 role、server_id" @keyup.enter="addProperty" />
        <el-button type="primary" plain @click="addProperty">添加参数</el-button>
      </div>

      <section class="conditions">
        <div class="conditions-heading">
          <div>
            <strong>条件校验</strong>
            <p>例如 chat_type=private 时要求 recipient；chat_type=family 时要求 family</p>
          </div>
          <el-button size="small" @click="addCondition">添加条件</el-button>
        </div>
        <el-empty v-if="!conditions().length" description="暂无条件规则" :image-size="48" />
        <div v-for="(condition, index) in conditions()" :key="index" class="condition-row">
          <div class="condition-fields">
            <label>当参数路径
              <el-input v-model="condition.when.path" placeholder="/chat_type" @input="sync" />
            </label>
            <label>等于（JSON 标量）
              <el-input :model-value="conditionEqualsText(index, condition)" placeholder='"private"' @update:model-value="updateConditionEquals(index, condition, $event)" />
            </label>
            <label>必须提供
              <el-select :model-value="condition.required ?? []" multiple filterable collapse-tags style="width:100%" placeholder="选择必填字段" @change="setConditionKeys(index, 'required', $event)">
                <el-option v-for="key in conditionKeys" :key="key" :label="key" :value="key" />
              </el-select>
            </label>
            <label>禁止提供
              <el-select :model-value="condition.forbidden ?? []" multiple filterable collapse-tags style="width:100%" placeholder="选择禁止字段" @change="setConditionKeys(index, 'forbidden', $event)">
                <el-option v-for="key in conditionKeys" :key="key" :label="key" :value="key" />
              </el-select>
            </label>
          </div>
          <div class="condition-footer">
            <el-alert v-if="conditionError(condition, index)" :title="conditionError(condition, index)" type="error" :closable="false" />
            <el-button link type="danger" @click="removeCondition(index)">删除条件</el-button>
          </div>
        </div>
      </section>
      <el-alert v-if="rootError" :title="rootError" type="error" :closable="false" />
    </template>

    <el-input
      v-else
      :model-value="modelValue"
      type="textarea"
      :rows="20"
      spellcheck="false"
      @update:model-value="updateRaw"
    />
    <el-alert v-if="mode === 'json' && rootError" :title="rootError" type="error" :closable="false" />
  </div>
</template>

<style scoped>
.schema-editor{width:100%;min-width:0}
.schema-toolbar{display:flex;align-items:center;gap:10px;margin-bottom:14px;flex-wrap:wrap}
.schema-meta{display:grid;grid-template-columns:1fr 1fr;gap:10px 14px;padding:12px;border:1px solid var(--el-border-color);border-radius:8px;background:var(--el-fill-color-lighter)}
.schema-meta label,.condition-fields label{display:flex;flex-direction:column;gap:5px;font-size:12px;color:var(--el-text-color-secondary)}
.schema-meta label:last-of-type{grid-column:1/-1}
.schema-root-heading{display:flex;align-items:center;gap:8px;margin:18px 0 8px}
.add-property{display:flex;gap:8px;max-width:600px;margin:12px 0 20px}
.conditions{border-top:1px solid var(--el-border-color);padding-top:16px;margin-top:18px}
.conditions-heading{display:flex;align-items:center;justify-content:space-between;gap:12px}
.conditions-heading p{font-size:12px;color:var(--el-text-color-secondary);margin:5px 0}
.condition-row{border:1px solid var(--el-border-color);border-radius:8px;padding:12px;margin:10px 0}
.condition-fields{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:10px 14px}
.condition-footer{display:flex;align-items:center;justify-content:space-between;gap:10px;margin-top:10px}
@media(max-width:760px){.schema-meta,.condition-fields{grid-template-columns:1fr}.schema-meta label:last-of-type{grid-column:auto}}
</style>
