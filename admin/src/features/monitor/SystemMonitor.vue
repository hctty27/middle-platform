<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { apiErrorMessage, sdkAdminApi } from '../../api/http'
import { format, line, summarize, type Series } from './dashboard'

const tabs = ['系统总览', '服务实例', '接口监控', '事件链路', '消息队列', '数据库监控', '告警记录']
const tab = ref(0)
const current = ref<Series[]>([])
const history = ref<Series[]>([])
const alerts = ref<Series[]>([])
const loading = ref(false)
const error = ref('')
const last = ref('')
const controller = new AbortController()
let timer: number | undefined
let nextHistory = 0

async function query(view: string) {
  const { data } = await sdkAdminApi.get<{ data: Series[] }>('/admin/system/monitor', {
    params: { view }, signal: controller.signal
  })
  return data.data
}
async function update() {
  if (loading.value || document.hidden) return
  loading.value = true
  try {
    const fresh = await query('now')
    if (nextHistory < Date.now()) {
      const [trends, records] = await Promise.all([query('trend'), query('alerts')])
      history.value = trends
      alerts.value = records
      nextHistory = Date.now() + 60000
    }
    current.value = fresh
    error.value = ''
    last.value = new Date().toLocaleTimeString()
  } catch (e) { error.value = apiErrorMessage(e, '监控刷新失败') }
  finally { loading.value = false }
}
onMounted(() => { void update(); timer = window.setInterval(update, 15000) })
onUnmounted(() => { window.clearInterval(timer); controller.abort() })
const model = computed(() => summarize(current.value))
const services = computed(() => model.value.instances.filter(r => r.job === 'middle-platform'))
const senders = computed(() => services.value.filter(r => r.service === 'sdk-service'))
const cards = computed(() => {
  const { sum, alerts } = model.value
  return [
    ['可采集实例', services.value.filter(s => s.online).length + ' / ' + services.value.length],
    ['请求 / 秒', format(sum('mp_dashboard_traffic'))],
    ['WAL 积压', format(sum('mp_wal_pending'))],
    ['NATS 待消费', format(sum('mp_nats_pending'))],
    ['入库 / 秒', format(sum('mp_dashboard_ingest'))],
    ['告警中', String(alerts.length)]
  ]
})
const trends = computed(() => [
  ['traffic', '接口请求 / 秒'], ['accepted', '生产者接收 / 秒'],
  ['published', 'NATS 确认 / 秒'], ['ingest', '写入明细 / 秒']
].map(([key, title]) => {
  const points = history.value.find(s => s.metric.__name__ === 'mp_dashboard_' + key)?.values ?? []
  return { title, path: line(points, Math.max(0, ...history.value.flatMap(s => (s.values ?? []).map(v => v[0])))),
    peak: format(Math.max(...points.map(p => Number(p[1])).filter(Number.isFinite))) }
}))
const details = computed(() => {
  const items = tab.value === 4 ? [
    ['代理连接（1 为正常）', 'nats_connected'], ['主流消息数', 'nats_stream_messages'],
    ['主流字节数', 'nats_stream_bytes'], ['最早积压（秒）', 'nats_oldest_seconds'],
    ['待消费', 'nats_pending'], ['待确认', 'nats_ack_pending'], ['重投中', 'nats_redelivered'],
    ['死信流保留数', 'nats_dlq_messages'], ['死信发布失败', 'ingest_dlq_errors_total']
  ] : [
    ['生产者已接收', 'events_accepted_total'], ['收到 PubAck', 'events_acked_total'],
    ['拒绝或确认超时', 'events_rejected_total'], ['发布耗尽', 'events_failed_total'],
    ['WAL 恢复', 'wal_recovered_total'], ['消费者接收（含重投）', 'ingest_received_total'],
    ['ClickHouse 写入', 'ingest_written_total'], ['消费确认成功', 'ingest_confirmed_total'],
    ['消费确认异常', 'ingest_ack_errors_total'], ['写入失败批次', 'ingest_write_errors_total'],
    ['已转死信', 'ingest_dlq_total'], ['订单同步异常', 'order_errors_total']
  ]
  return items.map(([title,key]) => [title,format(model.value.sum('mp_' + key))])
})
const past = computed(() => alerts.value.map(s => ({
  alertname: s.metric.alertname, instance: s.metric.instance, route: s.metric.route, stamp: s.values?.at(-1)?.[0] ?? 0
})).sort((a,b) => b.stamp-a.stamp))
</script>

<template>
  <main class="mp-page monitor">
    <div class="head">
      <div><h1>系统监控</h1><p>全部游戏 · 每 15 秒采集一次 · 最近刷新 {{ last || '—' }}</p></div>
      <el-button :loading="loading" @click="update">刷新指标</el-button>
    </div>
    <div class="sections">
      <button v-for="(label,i) in tabs" :key="label" :class="{selected:tab===i}" @click="tab=i">{{ label }}</button>
    </div>
    <el-alert v-if="error" :title="error + (last ? '，当前保留上次成功结果' : '')" type="error" :closable="false" />
    <el-empty v-if="!current.length && !error" :description="loading ? '正在获取监控指标' : '暂无数据，请检查采集目标和记录规则'" />
    <template v-if="current.length">
      <div v-if="tab===0" class="grid">
        <div v-for="[label,value] in cards" :key="label" class="tile"><span>{{ label }}</span><b>{{ value }}</b></div>
      </div>
      <div v-if="tab===0" class="charts">
        <div v-for="t in trends" :key="t.title" class="tile">
          <div class="head"><strong>{{ t.title }}</strong><span>峰值 {{ t.peak }}</span></div>
          <svg v-if="t.path" viewBox="0 0 600 110" preserveAspectRatio="none" role="img" :aria-label="t.title">
            <path d="M0 6H600M0 55H600M0 104H600" stroke="#e3eaf2" />
            <path :d="t.path" fill="none" stroke="#187e89" stroke-width="2" vector-effect="non-scaling-stroke" />
          </svg>
          <p v-else>暂无趋势数据</p>
          <div class="head"><span>60 分钟前</span><span>最近采样</span></div>
        </div>
      </div>
      <div v-if="tab===3 || tab===4" class="grid">
        <div v-for="[label,value] in details" :key="label" class="tile"><span>{{ label }}</span><b>{{ value }}</b></div>
      </div>
      <section class="tile scroll">
        <table v-if="tab===1 || tab===5">
          <thead><tr><th>服务</th><th>实例</th><th>采集</th>
            <template v-if="tab===1"><th>QPS</th><th>P99 ms</th><th>CPU %</th><th>堆内存 MiB</th><th>协程</th><th>GC 次数</th><th>运行小时</th></template>
            <template v-else><th>连接占用</th><th>已打开</th><th>上限</th><th>累计等待次数</th></template>
          </tr></thead>
          <tbody><tr v-for="s in model.instances" :key="s.service+s.instance">
            <td>{{ s.service }}</td><td>{{ s.instance }}</td><td :class="s.online?'ok':'bad'">{{ s.online?'正常':'异常' }}</td>
            <template v-if="tab===1"><td>{{ format(s.value('mp_dashboard_qps')) }}</td><td>{{ format(s.value('mp_dashboard_p99'),1000) }}</td>
              <td>{{ format(s.value('mp_dashboard_cpu')) }}</td><td>{{ format(s.value('mp_heap_bytes'),1/1048576) }}</td><td>{{ format(s.value('mp_goroutines')) }}</td>
              <td>{{ format(s.value('mp_gc_total')) }}</td><td>{{ format(s.value('mp_uptime_seconds'),1/3600) }}</td></template>
            <template v-else><td v-for="k in ['in_use','open','max','wait_total']" :key="k">{{ format(s.value('mp_db_'+k)) }}</td></template>
          </tr></tbody>
        </table>
        <table v-else-if="tab===2">
          <thead><tr><th>接口组</th><th>QPS</th><th>P99 ms</th><th>5xx / 秒</th><th>5xx 比例 %</th></tr></thead>
          <tbody><tr v-for="r in model.routes" :key="r.route"><td>{{ r.route }}</td><td>{{ format(r.rate) }}</td>
            <td>{{ format(r.p99,1000) }}</td><td>{{ format(r.errors) }}</td><td>{{ format(r.ratio,100) }}</td></tr></tbody>
        </table>
        <template v-else-if="tab===3 || tab===4">
          <h3>生产者本地队列</h3>
          <table><thead><tr><th>实例</th><th>模式</th><th>积压</th><th>最早等待（秒）</th><th>占用 MiB</th><th>上限 MiB</th><th>重试</th><th>读写错误</th></tr></thead>
            <tbody><tr v-for="s in senders" :key="s.instance"><td>{{ s.instance }}</td>
              <td>{{ s.value('mp_wal_enabled')===1?'WAL':s.value('mp_wal_enabled')===0?'内存':'—' }}</td>
              <td>{{ format(s.value('mp_wal_pending') ?? s.value('mp_memory_queue_depth')) }}</td>
              <td>{{ format(s.value('mp_wal_oldest_seconds')) }}</td><td>{{ format(s.value('mp_wal_bytes'),1/1048576) }}</td>
              <td>{{ format(s.value('mp_wal_capacity_bytes'),1/1048576) }}</td><td>{{ format(s.value('mp_wal_retries_total')) }}</td>
              <td>{{ format(s.value('mp_wal_errors_total')) }}</td></tr></tbody>
          </table>
        </template>
        <template v-else>
          <h3>当前告警</h3>
          <p v-if="!model.alerts.length">当前没有触发中的中台告警</p>
          <p v-for="(s,i) in model.alerts" :key="i" class="bad">{{ s.metric.alertname }} · {{ s.metric.instance || s.metric.route }} · {{ s.metric.severity }}</p>
          <template v-if="tab===6">
            <h3>过去 24 小时 · 每条规则和目标的最近触发采样</h3>
            <p v-for="(a,i) in past" :key="i">{{ new Date(a.stamp*1000).toLocaleString() }} · {{ a.alertname }} · {{ a.instance || a.route }}</p>
            <p v-if="!past.length">未采集到历史告警</p>
          </template>
        </template>
      </section>
      <p>— 表示没有采样。累计值按当前进程统计，重启会清零。投递和入库次数包含重试，不能相减推算丢失量。</p>
    </template>
  </main>
</template>

<style scoped>
.monitor{display:flex;flex-direction:column;gap:16px;color:#20334b;min-width:0}
.head,.sections{display:flex;align-items:center;justify-content:space-between;gap:12px}
.sections{justify-content:flex-start;flex-wrap:wrap;gap:4px}
.sections button{font:inherit;color:#56677d;background:transparent;border:0;border-radius:7px;padding:9px 14px;cursor:pointer}
.sections button.selected{background:#e0efff;color:#165ab0;font-weight:600}
.grid,.charts{display:grid;gap:12px;grid-template-columns:repeat(auto-fit,minmax(148px,1fr))}
.charts{grid-template-columns:repeat(auto-fit,minmax(min(100%,340px),1fr))}
.tile{background:white;border:1px solid #e1e7ee;border-radius:12px;padding:18px;min-width:0}
h1,h3,p{margin:0}h1{font-size:22px}h3{font-size:15px;margin-bottom:12px}
span,p{font-size:13px;color:#65778e;line-height:1.9}b{display:block;font-size:23px;margin-top:6px}
svg{display:block;width:100%;height:116px;margin:14px 0 4px}
.scroll{overflow:auto}table{width:100%;border-collapse:collapse;font-size:13px;white-space:nowrap}
th,td{text-align:left;padding:12px;border-bottom:1px solid #edf1f6;font-variant-numeric:tabular-nums}
th{background:#f6f9fc;color:#62718a}.bad{color:#c94235}.ok{color:#0c8570}
</style>
