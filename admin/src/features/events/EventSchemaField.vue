<script setup lang="ts">
import { computed, ref, watch } from 'vue'

import type { SchemaNode, SchemaType } from './eventSchemaTypes'

const props = defineProps<{
  name: string
  path: string
  node: SchemaNode
  required: boolean
  depth: number
}>()
const emit = defineEmits<{
  'required-change': [value: boolean]
  'invalid-change': [path: string, invalid: boolean]
  remove: []
  changed: []
}>()

const expanded = ref(true)
const newPropertyKey = ref('')
const addError = ref('')
const enumError = ref('')
const examplesError = ref('')
const examplesText = ref('')
const typeLabels: Record<SchemaType, string> = {
  object: '对象',
  string: '字符串',
  integer: '整数',
  boolean: '布尔值',
}
const children = computed(() => Object.entries(props.node.properties ?? {}))
const enumOptions = computed(() => (props.node.enum ?? []).map(value =>
  typeof value === 'string' ? value : String(value),
))

watch(() => props.node.examples, value => {
  examplesText.value = value === undefined ? '' : JSON.stringify(value, null, 2)
}, { immediate: true, deep: true })

function notify() {
  emit('changed')
}
function changeType(value: SchemaType) {
  emit('invalid-change', props.path, false)
  enumError.value = ''
  const node = props.node
  node.type = value
  if (value === 'object') {
    node.properties ??= {}
    node.required ??= []
    node.additionalProperties = false
    delete node.enum
    delete node.minimum
    delete node.maximum
    delete node.minLength
    delete node.maxLength
    delete node['x-non-blank']
    delete node['x-trimmed']
    delete node['x-max-event-time']
  } else {
    delete node.properties
    delete node.required
    delete node.additionalProperties
    delete node['x-conditions']
    if (value !== 'string') {
      delete node.minLength
      delete node.maxLength
      delete node['x-non-blank']
      delete node['x-trimmed']
    }
    if (value !== 'integer') {
      delete node.minimum
      delete node.maximum
      delete node['x-max-event-time']
    }
  }
  notify()
}
function setNumber(key: 'minimum' | 'maximum' | 'minLength' | 'maxLength', value: number | null | undefined) {
  if (value === null || value === undefined) delete props.node[key]
  else props.node[key] = value
  notify()
}
function updateEnum(value: unknown) {
  const values = Array.isArray(value) ? value.map(String) : []
  let parsed: unknown[]
  if (props.node.type === 'integer') {
    parsed = values.map(item => Number(item))
    if (values.some(item => !item.trim()) || parsed.some(item => !Number.isSafeInteger(item))) {
      enumError.value = '整数枚举必须是安全范围内的整数'
      emit('invalid-change', props.path + '/enum', true)
      return
    }
  } else if (props.node.type === 'boolean') {
    if (values.some(item => item !== 'true' && item !== 'false')) {
      enumError.value = '布尔枚举只能使用 true 或 false'
      emit('invalid-change', props.path + '/enum', true)
      return
    }
    parsed = values.map(item => item === 'true')
  } else {
    parsed = values
  }
  enumError.value = ''
  emit('invalid-change', props.path + '/enum', false)
  if (parsed.length) props.node.enum = parsed
  else delete props.node.enum
  notify()
}
function updateExamples(value: string) {
  examplesText.value = value
  if (!value.trim()) {
    delete props.node.examples
    examplesError.value = ''
    emit('invalid-change', props.path + '/examples', false)
    notify()
    return
  }
  try {
    const parsed: unknown = JSON.parse(value)
    if (!Array.isArray(parsed)) throw new Error()
    props.node.examples = parsed
    examplesError.value = ''
    emit('invalid-change', props.path + '/examples', false)
    notify()
  } catch {
    examplesError.value = '示例必须是合法的 JSON 数组'
    emit('invalid-change', props.path + '/examples', true)
  }
}
function addProperty() {
  const key = newPropertyKey.value.trim()
  if (!key || key.length > 128) {
    addError.value = '字段名不能为空且不能超过 128 个字符'
    return
  }
  if (Object.prototype.hasOwnProperty.call(props.node.properties ?? {}, key)) {
    addError.value = '字段已经存在'
    return
  }
  props.node.properties ??= {}
  props.node.properties[key] = { type: 'string' }
  props.node.additionalProperties = false
  props.node.required ??= []
  newPropertyKey.value = ''
  addError.value = ''
  notify()
}
function removeProperty(key: string) {
  if (!props.node.properties) return
  const childPath = props.path + '/' + key.replace(/~/g, '~0').replace(/\//g, '~1')
  emit('invalid-change', childPath, false)
  delete props.node.properties[key]
  props.node.required = (props.node.required ?? []).filter(item => item !== key)
  notify()
}
function setChildRequired(key: string, required: boolean) {
  const next = new Set(props.node.required ?? [])
  if (required) next.add(key)
  else next.delete(key)
  props.node.required = [...next]
  notify()
}
function forwardInvalid(path: string, invalid: boolean) {
  emit('invalid-change', path, invalid)
}
</script>

<template>
  <section class="schema-field" :class="{ nested: depth > 0 }">
    <div class="field-heading">
      <el-button text circle size="small" @click="expanded = !expanded">
        <span>{{ expanded ? '⌄' : '›' }}</span>
      </el-button>
      <strong>{{ name }}</strong>
      <el-tag size="small" :type="node.type === 'object' ? 'info' : 'success'">{{ typeLabels[node.type] }}</el-tag>
      <el-checkbox :model-value="required" @change="emit('required-change', Boolean($event))">必填</el-checkbox>
      <el-button link type="danger" size="small" @click="emit('remove')">删除</el-button>
    </div>

    <div v-show="expanded" class="field-content">
      <div class="field-grid">
        <label>中文名称
          <el-input v-model="node.title" placeholder="例如：角色 ID" @input="notify" />
        </label>
        <label>参数类型
          <el-select :model-value="node.type" style="width:100%" @change="changeType">
            <el-option label="对象 object" value="object" />
            <el-option label="字符串 string" value="string" />
            <el-option label="整数 integer" value="integer" />
            <el-option label="布尔值 boolean" value="boolean" />
          </el-select>
        </label>
        <label class="wide">参数说明
          <el-input v-model="node.description" type="textarea" :rows="2" placeholder="说明参数用途、来源或业务含义" @input="notify" />
        </label>
      </div>

      <template v-if="node.type === 'string'">
        <div class="constraint-row">
          <el-checkbox v-model="node['x-non-blank']" @change="notify">不能为空白字符</el-checkbox>
          <el-checkbox v-model="node['x-trimmed']" @change="notify">不允许首尾空格</el-checkbox>
          <label>最小长度 <el-input-number :model-value="node.minLength" :min="0" :max="100000" controls-position="right" @change="setNumber('minLength', $event)" /></label>
          <label>最大长度 <el-input-number :model-value="node.maxLength" :min="0" :max="100000" controls-position="right" @change="setNumber('maxLength', $event)" /></label>
        </div>
      </template>

      <template v-else-if="node.type === 'integer'">
        <div class="constraint-row">
          <label>最小值 <el-input-number :model-value="node.minimum" :controls="false" @change="setNumber('minimum', $event)" /></label>
          <label>最大值 <el-input-number :model-value="node.maximum" :controls="false" @change="setNumber('maximum', $event)" /></label>
          <el-checkbox v-model="node['x-max-event-time']" @change="notify">不能晚于事件发生时间</el-checkbox>
        </div>
      </template>

      <template v-if="node.type !== 'object'">
        <label class="field-label">枚举值（可选）
          <el-select
            :model-value="enumOptions"
            multiple
            filterable
            allow-create
            default-first-option
            clearable
            style="width:100%"
            placeholder="输入后回车添加枚举值"
            @change="updateEnum"
          />
        </label>
        <el-alert v-if="enumError" :title="enumError" type="error" :closable="false" />
      </template>

      <label class="field-label">参数示例（JSON 数组，可选）
        <el-input :model-value="examplesText" type="textarea" :rows="2" placeholder='例如：[\"r1001\"] 或 [1, 2]' @update:model-value="updateExamples" />
      </label>
      <el-alert v-if="examplesError" :title="examplesError" type="error" :closable="false" />

      <template v-if="node.type === 'object'">
        <div class="children-heading">
          <strong>子参数（{{ children.length }}）</strong>
          <el-tag size="small">禁止未定义字段</el-tag>
        </div>
        <EventSchemaField
          v-for="[key, child] in children"
          :key="key"
          :name="key"
          :path="path + '/' + key.replace(/~/g, '~0').replace(/\//g, '~1')"
          :node="child"
          :required="(node.required ?? []).includes(key)"
          :depth="depth + 1"
          @required-change="setChildRequired(key, $event)"
          @invalid-change="forwardInvalid"
          @remove="removeProperty(key)"
          @changed="notify"
        />
        <div class="add-property">
          <el-input v-model="newPropertyKey" placeholder="输入子参数 Key" @keyup.enter="addProperty" />
          <el-button :disabled="depth >= 8" @click="addProperty">添加子参数</el-button>
        </div>
        <el-alert v-if="addError" :title="addError" type="error" :closable="false" />
      </template>
    </div>
  </section>
</template>

<style scoped>
.schema-field{border:1px solid var(--el-border-color);border-radius:8px;padding:10px 12px;margin:9px 0;min-width:0}
.schema-field.nested{margin-left:18px;background:var(--el-fill-color-lighter)}
.field-heading{display:flex;align-items:center;gap:8px;min-height:30px;flex-wrap:wrap}
.field-heading strong{margin-right:4px;overflow-wrap:anywhere}
.field-heading :deep(.el-checkbox){margin-left:auto;margin-right:4px}
.field-content{padding:12px 2px 2px}
.field-grid{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:10px 14px}
.field-grid label,.field-label,.constraint-row label{display:flex;flex-direction:column;gap:5px;font-size:12px;color:var(--el-text-color-secondary)}
.field-grid .wide{grid-column:1/-1}
.constraint-row{display:flex;align-items:center;gap:14px;flex-wrap:wrap;margin:12px 0}
.constraint-row label{min-width:130px}
.field-label{margin:12px 0}
.children-heading{display:flex;align-items:center;gap:8px;margin:16px 0 6px}
.add-property{display:flex;gap:8px;margin:10px 0 4px;max-width:520px}
@media(max-width:720px){.field-grid{grid-template-columns:1fr}.field-grid .wide{grid-column:auto}.schema-field.nested{margin-left:8px}}
</style>
