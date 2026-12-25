export type Point = [number, string]
export interface Series {
  metric: Record<string, string>
  value?: Point
  values?: Point[]
}

export function numberOf(s?: Series) {
  const n = Number(s?.value?.[1])
  return Number.isFinite(n) ? n : undefined
}

export function format(n?: number, factor = 1) {
  return n == null || !Number.isFinite(n) ? '—' : (n * factor).toLocaleString('zh-CN', { maximumFractionDigits: 2 })
}

export function summarize(data: Series[]) {
  const byName = (name: string) => data.filter(s => s.metric.__name__ === name)
  const sum = (name: string) => {
    const values = byName(name).map(numberOf).filter((n): n is number => n != null)
    return values.length ? values.reduce((a, b) => a + b, 0) : undefined
  }
  const instances = byName('up').map(s => {
    const { instance, service, job } = s.metric
    const value = (name: string) => numberOf(byName(name).find(row =>
      row.metric.instance === instance && (!row.metric.service || row.metric.service === service)))
    return { instance, service, job, online: numberOf(s) === 1, value }
  }).sort((a, b) => Number(a.online) - Number(b.online) || a.service?.localeCompare(b.service))
  const routes = byName('mp_dashboard_route_qps').map(s => {
    const route = s.metric.route
    const get = (name: string) => numberOf(byName(name).find(row => row.metric.route === route))
    const rate = numberOf(s)
    const errors = get('mp_dashboard_route_errors')
    return { route, rate, p99: get('mp_dashboard_route_p99'), errors, ratio: rate && errors != null ? errors / rate : undefined }
  }).sort((a,b) => (b.rate ?? 0) - (a.rate ?? 0))
  return { sum, instances, routes, alerts: byName('ALERTS') }
}

// Split at missing scrapes so a collection outage is never drawn as a zero.
export function line(points: Point[], end: number) {
  const max = Math.max(1, ...points.map(p => Number(p[1])).filter(Number.isFinite))
  let last = 0
  let path = ''
  for (const [ts, raw] of points) {
    if (!Number.isFinite(Number(raw))) continue
    const x = 600 * (1 - (end - ts) / 3600)
    const y = 104 - 98 * Number(raw) / max
    path += (last && ts - last <= 90 ? 'L' : 'M') + x + ',' + y
    last = ts
  }
  return path
}
