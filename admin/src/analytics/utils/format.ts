export function formatInt(value: number | null | undefined): string {
  const n = typeof value === 'number' && Number.isFinite(value) ? Math.round(value) : 0
  return n.toLocaleString('zh-CN')
}

export function formatYuanFromCent(cent: number | null | undefined, digits = 2): string {
  const n = typeof cent === 'number' && Number.isFinite(cent) ? cent / 100 : 0
  return n.toLocaleString('zh-CN', { minimumFractionDigits: digits, maximumFractionDigits: digits })
}

export function formatYuan(value: number | null | undefined, digits = 2): string {
  const n = typeof value === 'number' && Number.isFinite(value) ? value : 0
  return n.toLocaleString('zh-CN', { minimumFractionDigits: digits, maximumFractionDigits: digits })
}

export function formatPercent(value: number | null | undefined, digits = 2): string {
  const n = typeof value === 'number' && Number.isFinite(value) ? value : 0
  return `${n.toFixed(digits)}%`
}

export function formatMinutes(value: number | null | undefined): string {
  const n = typeof value === 'number' && Number.isFinite(value) ? value : 0
  return `${n.toFixed(1)}m`
}

export interface DeltaBadge {
  text: string
  tone: 'up' | 'down' | 'flat' | 'na'
}

export function formatDelta(delta: number | null | undefined): DeltaBadge {
  if (delta === null || delta === undefined || !Number.isFinite(delta)) {
    return { text: '无基期', tone: 'na' }
  }
  if (Math.abs(delta) < 0.01) {
    return { text: '0.00%', tone: 'flat' }
  }
  if (delta > 0) {
    return { text: `+${delta.toFixed(2)}%`, tone: 'up' }
  }
  return { text: `${delta.toFixed(2)}%`, tone: 'down' }
}

/** 格式化本地 Asia/Shanghai YYYY-MM-DD 日期字符串 */
export function shanghaiDateString(offsetDays = 0): string {
  const now = new Date()
  const shanghaiMs = now.getTime() + (now.getTimezoneOffset() + 480) * 60_000 + offsetDays * 86_400_000
  const d = new Date(shanghaiMs)
  const y = d.getFullYear()
  const m = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  return `${y}-${m}-${day}`
}

export function shanghaiMonthStartString(): string {
  const today = shanghaiDateString(0)
  return `${today.slice(0, 7)}-01`
}

function escapeCSVCell(value: string | number | null | undefined): string {
  const raw = value === null || value === undefined ? '' : String(value)
  if (/[",\r\n]/.test(raw)) {
    return `"${raw.replace(/"/g, '""')}"`
  }
  return raw
}

export function exportCSV(filename: string, headers: string[], rows: Array<Array<string | number | null | undefined>>): void {
  const lines = [
    headers.map(escapeCSVCell).join(','),
    ...rows.map(row => row.map(escapeCSVCell).join(','))
  ]
  // UTF-8 BOM 确保 Excel 打开中文无乱码
  const blob = new Blob(['\uFEFF' + lines.join('\r\n')], { type: 'text/csv;charset=utf-8;' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  document.body.appendChild(link)
  link.click()
  document.body.removeChild(link)
  URL.revokeObjectURL(url)
}
