<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { ECharts } from 'echarts/core'
import type { ECOption } from '../echarts'

const props = withDefaults(defineProps<{
  option: ECOption | null
  height?: string
  loading?: boolean
  empty?: boolean
  emptyText?: string
}>(), {
  height: '280px',
  loading: false,
  empty: false,
  emptyText: '当前筛选条件下暂无数据'
})

const elRef = ref<HTMLDivElement | null>(null)
let chart: ECharts | null = null
let ro: ResizeObserver | null = null
let disposed = false

async function ensureChart(): Promise<ECharts | null> {
  if (disposed || !elRef.value) return null
  if (chart) return chart
  const mod = await import('../echarts')
  if (disposed || !elRef.value) return null
  chart ??= mod.echarts.init(elRef.value)
  return chart
}

async function render() {
  if (props.empty || !props.option) {
    chart?.clear()
    return
  }
  const inst = await ensureChart()
  if (!inst || disposed || props.empty || !props.option) return
  const raw = props.option
  const option: ECOption =
    raw.tooltip && !Array.isArray(raw.tooltip) && raw.tooltip.appendTo === undefined
      ? { ...raw, tooltip: { ...raw.tooltip, appendTo: 'body' } }
      : raw
  inst.setOption(option, { notMerge: true, lazyUpdate: true })
}

watch(() => [props.option, props.empty] as const, () => {
  void render()
}, { deep: false })

onMounted(() => {
  void render()
  if (elRef.value && typeof ResizeObserver !== 'undefined') {
    ro = new ResizeObserver(() => chart?.resize())
    ro.observe(elRef.value)
  }
})

onBeforeUnmount(() => {
  disposed = true
  ro?.disconnect()
  ro = null
  chart?.dispose()
  chart = null
})
</script>

<template>
  <div class="aw-chart-box" :style="{ height }" v-loading="loading">
    <div ref="elRef" class="aw-chart-canvas" />
    <div v-if="!loading && empty" class="aw-chart-empty">{{ emptyText }}</div>
  </div>
</template>
