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

const containerRef = ref<HTMLDivElement | null>(null)
let chart: ECharts | null = null
let resizeObserver: ResizeObserver | null = null
let disposed = false

async function ensureChart(): Promise<ECharts | null> {
  if (disposed || !containerRef.value) return null
  if (chart) return chart
  const mod = await import('../echarts')
  if (disposed || !containerRef.value) return null
  chart = mod.echarts.init(containerRef.value)
  return chart
}

async function renderOption() {
  if (props.empty || !props.option) {
    chart?.clear()
    return
  }
  const instance = await ensureChart()
  if (!instance) return
  const raw = props.option
  const option: ECOption =
    raw.tooltip && !Array.isArray(raw.tooltip) && raw.tooltip.appendTo === undefined
      ? { ...raw, tooltip: { ...raw.tooltip, appendTo: 'body' } }
      : raw
  instance.setOption(option, { notMerge: true, lazyUpdate: true })
}

watch(() => [props.option, props.empty] as const, () => {
  void renderOption()
}, { deep: false })

onMounted(() => {
  void renderOption()
  if (containerRef.value && typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver(() => {
      chart?.resize()
    })
    resizeObserver.observe(containerRef.value)
  }
})

onBeforeUnmount(() => {
  disposed = true
  resizeObserver?.disconnect()
  resizeObserver = null
  chart?.dispose()
  chart = null
})
</script>

<template>
  <div class="oa-chart-box" :style="{ height }" v-loading="loading">
    <div ref="containerRef" class="oa-chart-canvas" />
    <div v-if="!loading && empty" class="oa-chart-empty">{{ emptyText }}</div>
  </div>
</template>
