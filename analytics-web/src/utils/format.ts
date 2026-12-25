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

export function formatMultiple(value: number | null | undefined, digits = 2): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—'
  return `${value.toFixed(digits)}x`
}

export interface DeltaBadge {
  text: string
  tone: 'up' | 'down' | 'flat' | 'na'
}

export function formatDelta(delta: number | null | undefined): DeltaBadge {
  if (delta === null || delta === undefined || !Number.isFinite(delta)) {
    return { text: '无基期', tone: 'na' }
  }
  if (Math.abs(delta) < 0.01) return { text: '0.00%', tone: 'flat' }
  if (delta > 0) return { text: `+${delta.toFixed(2)}%`, tone: 'up' }
  return { text: `${delta.toFixed(2)}%`, tone: 'down' }
}

export function shanghaiDateString(offsetDays = 0): string {
  const now = new Date()
  const shanghaiMs = now.getTime() + (now.getTimezoneOffset() + 480) * 60_000 + offsetDays * 86_400_000
  const d = new Date(shanghaiMs)
  const y = d.getFullYear()
  const m = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  return `${y}-${m}-${day}`
}

export function saveBlob(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  document.body.removeChild(a)
  URL.revokeObjectURL(url)
}
