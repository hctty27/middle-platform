<script setup lang="ts">
import { computed } from 'vue'
import { useMetricMap } from '../composables/useAnalyticsContext'

const props = withDefaults(defineProps<{
  metricKey: string
  label?: string
  short?: boolean
}>(), {
  short: false
})

const metricsMap = useMetricMap()
const def = computed(() => metricsMap.value[props.metricKey])
const displayText = computed(() => {
  if (props.label) return props.label
  if (!def.value) return props.metricKey
  return props.short ? (def.value.short_name || def.value.name) : def.value.name
})
</script>

<template>
  <span class="oa-metric-label">
    <span>{{ displayText }}</span>
    <el-popover
      v-if="def"
      placement="top"
      :width="300"
      trigger="hover"
      :show-after="120"
    >
      <template #reference>
        <button
          type="button"
          class="oa-metric-help"
          :aria-label="`${displayText}口径说明`"
          @click.stop
        >?</button>
      </template>
      <div class="oa-metric-tip">
        <div class="oa-metric-tip-title">{{ def.name }}</div>
        <div class="oa-metric-tip-formula">{{ def.formula }}</div>
        <div>{{ def.description }}</div>
        <div v-if="def.caveat" class="oa-metric-tip-caveat">{{ def.caveat }}</div>
      </div>
    </el-popover>
  </span>
</template>
