<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import JsonConfigEditor from './JsonConfigEditor.vue'
import {
  getConfigSchema, getConfigValue, getConfigJsonValue, parseConfigObject, redactConfig,
  setConfigJsonValue, setConfigValue, validateConfigAgainstSchema,
  getChannelAppFeatureEnvJson, normalizeChannelAppFeaturesConfig,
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
const activeFeaturesEnv = ref<'test' | 'prod'>('test')
const jsonDrafts = ref<Record<string, string>>({})
let lastEmittedModelValue: string | null = null
let sequence = 0

function refreshJsonDrafts(raw: string) {
  const next: Record<string, string> = {}
  for (const [key, rule] of Object.entries(schema.value?.schema.properties ?? {})) {
    if (rule['x-editor'] === 'env-json' && props.nodeType === 'channel_app') {
      for (const env of ['test', 'prod'] as const) {
        const path = 'features.' + env
        try { next[path] = getChannelAppFeatureEnvJson(raw, env) }
        catch { next[path] = '{}' }
      }
    } else if (rule['x-editor'] === 'json') {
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
    if (rule.type === 'object' && rule.properties && rule['x-editor'] !== 'env-json') {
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
    const paths = rule['x-editor'] === 'env-json' && props.nodeType === 'channel_app'
      ? (['test', 'prod'] as const).map(env => 'features.' + env)
      : rule['x-editor'] === 'json' ? [key] : []
    for (const path of paths) {
      const env = path.startsWith('features.') ? path.slice('features.'.length) : ''
      const valueRule = env
        ? rule.properties?.[env]
        : rule
      let value: unknown
      try {
        const fallback = env
          ? getChannelAppFeatureEnvJson(props.modelValue, env as 'test' | 'prod')
          : getConfigJsonValue(props.modelValue, path)
        value = JSON.parse(jsonDrafts.value[path] ?? fallback)
      } catch { return path + ' JSON 格式错误' }
      if (value === null || Array.isArray(value) || typeof value !== 'object') {
        return path + ' 必须是 JSON 对象'
      }
      if (valueRule?.['x-maxBytes'] !== undefined &&
        new TextEncoder().encode(JSON.stringify(value)).length > valueRule['x-maxBytes']) {
        return path + ' 不能超过 ' + valueRule['x-maxBytes'] + ' 字节'
      }
    }
  }
  return ''
})
const validationError = computed(() => {
  if (jsonDraftError.value) return jsonDraftError.value
  try {
    const validationRaw = schema.value && props.nodeType === 'channel_app'
      ? normalizeChannelAppFeaturesConfig(props.modelValue)
      : props.modelValue
    if (schema.value) validateConfigAgainstSchema(validationRaw, schema.value.schema, props.scope === 'base')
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
function changeField(key: string, value: string) {
  try { emit('update:modelValue', setConfigValue(props.modelValue, key, value)) }
  catch { ElMessage.warning('当前 JSON 无效，请先在高级配置中修正') }
}
function jsonValueOf(key: string): string {
  if (key.startsWith('features.') && props.nodeType === 'channel_app') {
    const env = key.slice('features.'.length)
    if (env === 'test' || env === 'prod') {
      return jsonDrafts.value[key] ?? getChannelAppFeatureEnvJson(props.modelValue, env)
    }
  }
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
function displayValue(field: FormField): string {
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
          <el-tabs v-if="field.key === 'features' && field.rule['x-editor'] === 'env-json'"
                   v-model="activeFeaturesEnv" class="features-env-tabs">
            <el-tab-pane label="测试环境" name="test">
              <JsonConfigEditor :model-value="jsonValueOf('features.test')" :rows="8"
                                @update:model-value="(value: string) => changeJsonField('features.test', value)" />
            </el-tab-pane>
            <el-tab-pane label="正式环境" name="prod">
              <JsonConfigEditor :model-value="jsonValueOf('features.prod')" :rows="8"
                                @update:model-value="(value: string) => changeJsonField('features.prod', value)" />
            </el-tab-pane>
          </el-tabs>
          <JsonConfigEditor v-else-if="field.rule['x-editor'] === 'json'"
                            :model-value="jsonValueOf(field.key)" :rows="8"
                            @update:model-value="(value: string) => changeJsonField(field.key, value)" />
          <el-select v-else-if="field.rule.enum?.length" :model-value="valueOf(field.key)"
                     :placeholder="field.rule['x-placeholder'] || '请选择'"
                     clearable style="width:100%"
                     @update:model-value="(value: string) => changeField(field.key, value)">
            <el-option v-for="choice in field.rule.enum.filter(item => item !== '')" :key="choice" :value="choice" :label="field.rule['x-enum-labels']?.[choice] || choice" />
          </el-select>
          <el-input v-else :model-value="valueOf(field.key)"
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
            <el-tabs v-if="field.key === 'features' && field.rule['x-editor'] === 'env-json'"
                     v-model="activeFeaturesEnv" class="features-env-tabs">
              <el-tab-pane label="测试环境" name="test">
                <JsonConfigEditor :model-value="jsonValueOf('features.test')" :rows="8" readonly />
              </el-tab-pane>
              <el-tab-pane label="正式环境" name="prod">
                <JsonConfigEditor :model-value="jsonValueOf('features.prod')" :rows="8" readonly />
              </el-tab-pane>
            </el-tabs>
            <JsonConfigEditor v-else-if="field.rule['x-editor'] === 'json'"
                              :model-value="jsonValueOf(field.key)" :rows="8" readonly />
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
