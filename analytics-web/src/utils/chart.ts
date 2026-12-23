import type { AiChartSpec } from '../api/aiClient'
import type { ECOption } from '../echarts'

// 未成熟的留存和 LTV 由接口返回 null，不能与真实的 0 混淆。
function chartValue(value: unknown): number | null {
  if (typeof value !== 'number' && (typeof value !== 'string' || !value.trim())) return null
  const number = Number(value)
  return Number.isFinite(number) ? number : null
}

export function buildAiChartOption(spec: AiChartSpec): ECOption {
  const xData = spec.rows.map(r => String(r[spec.x_field] ?? ''))
  if (spec.chart_type === 'pie') {
    const yf = spec.y_fields[0]
    return {
      tooltip: { trigger: 'item', formatter: '{b}: {c} ({d}%)' },
      legend: { type: 'scroll', bottom: 0, left: 'center', itemWidth: 12, itemHeight: 8, textStyle: { color: '#475569', fontSize: 11 } },
      series: [{
        name: spec.y_labels[0] || yf,
        type: 'pie',
        radius: ['42%', '68%'],
        center: ['50%', '43%'],
        label: { show: false },
        stillShowZeroSum: false,
        data: spec.rows.flatMap((row, idx) => {
          const value = chartValue(row[yf])
          return value === null ? [] : [{ name: xData[idx], value }]
        }).slice(0, 12)
      }]
    }
  }
  const palette = ['#1d4ed8', '#0d9488', '#d97706', '#6366f1', '#dc2626']
  return {
    tooltip: { trigger: 'axis' },
    legend: { type: 'scroll', top: 2, left: 'center', itemWidth: 12, itemHeight: 8, textStyle: { color: '#475569', fontSize: 11 } },
    grid: { left: 16, right: 16, top: 38, bottom: 12, containLabel: true },
    xAxis: {
      type: 'category',
      data: xData,
      axisLine: { lineStyle: { color: '#e2e8f0' } },
      axisLabel: { color: '#64748b', fontSize: 11 }
    },
    yAxis: {
      type: 'value',
      splitLine: { lineStyle: { color: '#f1f5f9' } },
      axisLabel: { color: '#64748b', fontSize: 11 }
    },
    series: spec.y_fields.map((yf, idx) => ({
      name: spec.y_labels[idx] || yf,
      type: spec.chart_type === 'line' ? 'line' : 'bar',
      barMaxWidth: 26,
      smooth: 0.2,
      itemStyle: { color: palette[idx % palette.length] },
      data: spec.rows.map(r => chartValue(r[yf]))
    }))
  }
}
