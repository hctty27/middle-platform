<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import JsonConfigEditor from './JsonConfigEditor.vue'
import EventArchiveEditor from './EventArchiveEditor.vue'
import {
  getConfigSchema, getConfigValue, getConfigScalarValue, getConfigJsonValue, parseConfigObject, redactConfig,
  setConfigJsonValue, setConfigScalarValue, setConfigValue, validateConfigAgainstSchema,
  type FieldSchema, type SchemaResponse, type ConfigScope
} from '../api/configSchemaApi'
import { apiErrorMessage } from '../api/http'

const props = withDefaults(defineProps<{
  modelValue: string
  nodeType: string
  scope: ConfigScope
  readonly?: boolean
}>(), { readonly: false })
const emit = defineEmits<{
  'update:modelValue': [value: string]
  'validation-change': [message: string]
}>()
const schema = ref<SchemaResponse | null>(null)
const fetchError = ref('')
const loading = ref(false)
const advanced = ref<string[]>([])
const jsonDrafts = ref<Record<string, string>>({})
let lastEmittedModelValue: string | null = null
let sequence = 0

function refreshJsonDrafts(raw: string) {
  const next: Record<string, string> = {}
  for (const [key, rule] of Object.entries(schema.value?.schema.properties ?? {})) {
    if ((rule['x-editor'] === 'json' || rule['x-editor'] === 'event-archive')) {
      try { next[key] = getConfigJsonValue(raw, key) }
      catch { next[key] = '{}' }
    }
  }
  jsonDrafts.value = next
}

watch(() => props.modelValue, value => {
  if (lastEmittedModelValue === value) {
    lastEmittedModelValue = null
    return
  }
  refreshJsonDrafts(value)
}, { immediate: true })

watch(schema, () => refreshJsonDrafts(props.modelValue))

watch(() => [props.scope, props.nodeType] as const, async ([scope, nodeType]) => {
  const request = ++sequence
  schema.value = null
  fetchError.value = ''
  loading.value = true
  try {
    const result = await getConfigSchema(scope, nodeType)
    if (request === sequence) schema.value = result
  } catch (error) {
    if (request === sequence) fetchError.value = apiErrorMessage(error, '读取配置字段定义失败')
  } finally {
    if (request === sequence) loading.value = false
  }
}, { immediate: true })

interface FormField {
  key: string
  title: string
  group: string
  order: number
  rule: FieldSchema
}
const fields = computed<FormField[]>(() => {
  const result: FormField[] = []
  for (const [key, rule] of Object.entries(schema.value?.schema.properties ?? {})) {
    const group = rule['x-group'] || '其他配置'
    if (rule.type === 'object' && rule.properties && rule['x-editor'] !== 'event-archive') {
      for (const [nestedKey, nestedRule] of Object.entries(rule.properties)) {
        result.push({
          key: key + '.' + nestedKey, title: nestedRule.title || nestedKey,
          group, order: (rule['x-order'] ?? 0) * 100 + (nestedRule['x-order'] ?? 0),
          rule: nestedRule
        })
      }
    } else {
      result.push({ key, title: rule.title || key, group, order: (rule['x-order'] ?? 0) * 100, rule })
    }
  }
  return result.sort((a, b) => a.order - b.order)
})
const groups = computed(() => {
  const result = new Map<string, FormField[]>()
  for (const field of fields.value) {
    if (!result.has(field.group)) result.set(field.group, [])
    result.get(field.group)!.push(field)
  }
  return [...result].map(([name, items]) => ({ name, items }))
})
const jsonDraftError = computed(() => {
  for (const [key, rule] of Object.entries(schema.value?.schema.properties ?? {})) {
    if (rule['x-editor'] !== 'json') continue
    let value: unknown
    try { value = JSON.parse(jsonDrafts.value[key] ?? getConfigJsonValue(props.modelValue, key)) }
    catch { return key + ' JSON 格式错误' }
    if (value === null || Array.isArray(value) || typeof value !== 'object') {
      return key + ' 必须是 JSON 对象'
    }
    if (rule['x-maxBytes'] !== undefined &&
      new TextEncoder().encode(JSON.stringify(value)).length > rule['x-maxBytes']) {
      return key + ' 不能超过 ' + rule['x-maxBytes'] + ' 字节'
    }
  }
  return ''
})
const validationError = computed(() => {
  if (jsonDraftError.value) return jsonDraftError.value
  try {
    if (schema.value) validateConfigAgainstSchema(props.modelValue, schema.value.schema, props.scope === 'base')
    else parseConfigObject(props.modelValue)
    return ''
  } catch (error) { return error instanceof Error ? error.message : '配置格式错误' }
})
watch(validationError, value => emit('validation-change', value), { immediate: true })

const displayedRaw = computed(() => {
  if (!props.readonly) return props.modelValue
  if (!schema.value) return '{}'
  try { return redactConfig(props.modelValue, schema.value.schema) }
  catch { return '配置格式不正确' }
})
function valueOf(key: string): string {
  try { return getConfigValue(props.modelValue, key) }
  catch { return '' }
}
function scalarValueOf(key: string): string | number | boolean | undefined {
  try { return getConfigScalarValue(props.modelValue, key) }
  catch { return undefined }
}
function switchValueOf(field: FormField): number | boolean {
  const value = scalarValueOf(field.key)
  if (field.rule.type === 'boolean') return typeof value === 'boolean' ? value : field.rule.default === true
  return value === 1 ? 1 : 0
}
function changeSwitchField(key: string, value: string | number | boolean) {
  if (value !== 0 && value !== 1 && typeof value !== 'boolean') return
  try { emit('update:modelValue', setConfigScalarValue(props.modelValue, key, value)) }
  catch { ElMessage.warning('当前 JSON 无效，请先在高级配置中修正') }
}
function changeField(key: string, value: string) {
  try { emit('update:modelValue', setConfigValue(props.modelValue, key, value)) }
  catch { ElMessage.warning('当前 JSON 无效，请先在高级配置中修正') }
}
function jsonValueOf(key: string): string {
  return jsonDrafts.value[key] ?? getConfigJsonValue(props.modelValue, key)
}
function changeJsonField(key: string, value: string) {
  jsonDrafts.value[key] = value
  try {
    const next = setConfigJsonValue(props.modelValue, key, value)
    lastEmittedModelValue = next === props.modelValue ? null : next
    emit('update:modelValue', next)
  } catch {
    // Keep an incomplete local draft while the JSON editor reports its syntax error.
  }
}
function inputName(field: FormField): string {
  // Use a stable, non-login field name so browser password managers do not
  // mistake API keys for a username/password pair.
  return 'sdk-config-field-' + field.key.split('.').join('-')
}
function displayValue(field: FormField): string {
  const scalar = scalarValueOf(field.key)
  if (field.rule['x-editor'] === 'switch') {
    if (field.rule.type === 'boolean') return switchValueOf(field) ? '开启' : '关闭'
    return scalar === 1 ? '开启' : scalar === 0 ? '关闭' : '未配置'
  }
  const value = valueOf(field.key)
  if (!value) return typeof field.rule.default === 'string' ? '默认：' + field.rule.default : '未配置'
  return field.rule.writeOnly ? '已配置（隐藏）' : (field.rule['x-enum-labels']?.[value] || value)
}
</script>

<template>
  <div class="business-config-editor" v-loading="loading">
    <el-alert v-if="fetchError" :title="fetchError" type="warning" :closable="false" show-icon />
    <template v-if="fields.length && !readonly">
      <section v-for="group in groups" :key="group.name" class="config-field-group">
        <div class="section-heading"><h3>{{ group.name }}</h3></div>
        <el-form-item v-for="field in group.items" :key="field.key" :label="field.title">
          <el-switch v-if="field.rule['x-editor'] === 'switch'"
                     :model-value="switchValueOf(field)" :active-value="field.rule.type === 'boolean' ? true : 1" :inactive-value="field.rule.type === 'boolean' ? false : 0"
                     active-text="开启" inactive-text="关闭"
                     @change="(value: string | number | boolean) => changeSwitchField(field.key, value)" />
          <JsonConfigEditor v-else-if="field.rule['x-editor'] === 'json'"
                            :model-value="jsonValueOf(field.key)" :rows="8"
                            @update:model-value="(value: string) => changeJsonField(field.key, value)" />
          <EventArchiveEditor v-else-if="field.rule['x-editor'] === 'event-archive'" :model-value="jsonValueOf(field.key)" @update:model-value="(value: string) => changeJsonField(field.key, value)" />
          <el-select v-else-if="field.rule.enum?.length" :model-value="valueOf(field.key)"
                     :placeholder="field.rule['x-placeholder'] || '请选择'"
                     clearable style="width:100%"
                     @update:model-value="(value: string) => changeField(field.key, value)">
            <el-option v-for="choice in field.rule.enum.filter(item => item !== '')" :key="choice" :value="choice" :label="field.rule['x-enum-labels']?.[String(choice)] || choice" />
          </el-select>
          <el-input v-else :model-value="valueOf(field.key)"
                    :id="inputName(field)" :name="inputName(field)"
                    :placeholder="field.rule['x-placeholder'] || (typeof field.rule.default === 'string' ? '默认：' + field.rule.default : '')"
                    :type="field.rule.writeOnly ? 'password' : 'text'"
                    :show-password="!!field.rule.writeOnly"
                    :autocomplete="field.rule.writeOnly ? 'new-password' : 'off'" clearable
                    @update:model-value="(value: string) => changeField(field.key, value)" />
          <div class="muted form-tip">{{ field.rule.description }}（{{ field.key }}）</div>
        </el-form-item>
      </section>
    </template>
    <template v-else-if="fields.length">
      <section v-for="group in groups" :key="group.name" class="config-field-group">
        <div class="section-heading"><h3>{{ group.name }}</h3></div>
        <el-descriptions :column="1" border>
          <el-descriptions-item v-for="field in group.items" :key="field.key" :label="field.title">
            <JsonConfigEditor v-if="field.rule['x-editor'] === 'json'"
                              :model-value="jsonValueOf(field.key)" :rows="8" readonly />
            <EventArchiveEditor v-else-if="field.rule['x-editor'] === 'event-archive'" :model-value="jsonValueOf(field.key)" readonly />
            <template v-else>{{ displayValue(field) }}</template>
          </el-descriptions-item>
        </el-descriptions>
      </section>
    </template>
    <p v-else-if="!loading && !fetchError" class="muted">当前节点没有预置业务字段，支持通过高级 JSON 自定义扩展。</p>
    <el-alert v-if="validationError" :title="validationError" type="error" :closable="false" show-icon />
    <el-collapse v-model="advanced" class="config-advanced">
      <el-collapse-item title="高级 JSON 配置" name="json">
        <p class="muted">与表单共用同一份 config；未知扩展字段会被保留。原始配置可能包含密钥，请谨慎操作。</p>
        <JsonConfigEditor :model-value="displayedRaw" :readonly="readonly" :rows="10"
                          @update:model-value="emit('update:modelValue', $event)" />
      </el-collapse-item>
    </el-collapse>
  </div>
</template>
