import { test } from 'node:test'
import assert from 'node:assert/strict'
import { format, line, summarize } from '../src/features/monitor/dashboard.ts'

const sample = (name, value, labels={}) => ({metric:{__name__:name,...labels},value:[1,String(value)]})
test('zero, missing, NaN and stale counters are distinct', () => {
  const data = summarize([sample('mp_wal_pending',0),sample('mp_wal_pending','NaN')])
  assert.equal(format(data.sum('mp_wal_pending')), '0')
  assert.equal(format(data.sum('mp_wal_oldest_seconds')), '—')
})
test('groups instances by service and target and computes route percentages', () => {
  const labels = {service:'sdk-service',instance:'localhost:8221',job:'middle-platform'}
  const route = {route:'/api/service/events'}
  const data = summarize([sample('up',1,labels),sample('mp_wal_pending',27,labels),
    sample('up',0,{...labels,instance:'localhost:8222'}),sample('mp_dashboard_route_errors',2,route),
    sample('mp_dashboard_route_qps',40,route),sample('ALERTS',1,{alertname:'MPInstanceDown'})])
  assert.equal(data.instances[0].online,false)
  assert.equal(data.instances[0].value('mp_wal_pending'),undefined)
  assert.equal(data.instances[1].value('mp_wal_pending'),27)
  assert.equal(data.routes[0].ratio,.05)
  assert.equal(data.alerts.length,1)
})
test('missing samples break the trend line', () => {
  assert.match(line([[1000,'1'],[1060,'3'],[1400,'4']],1400),/^M[^M]+L[^M]+M/)
  assert.equal(line([[1000,'NaN']],1000),'')
})
