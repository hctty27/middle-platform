import assert from 'node:assert/strict'
import { execFile } from 'node:child_process'
import { createServer } from 'node:http'
import { test } from 'node:test'
import { promisify } from 'node:util'
import { buildAdReward, formatPowerShellCurl, isProductionMutation, testOrderEnvironment } from '../src/features/platform/requestPreview.ts'

const reward = { openId: '用户', adUnitId: 'ad-1', logId: '', logIdAsNumber: false, serverId: '', ext: '' }

test('reward payload retains log ID type and exact integer digits', () => {
  assert.equal(buildAdReward(reward).requestBody, '{"open_id":"用户","ad_unit_id":"ad-1"}')
  const id = '900719925474099312345'
  const numeric = buildAdReward({ ...reward, logId: id, logIdAsNumber: true })
  assert.match(numeric.requestBody, new RegExp(`"log_id":${id}\\}$`))
  assert.deepEqual(numeric.signatureValues, ['用户', 'ad-1', id, '', ''])
  assert.equal(JSON.parse(buildAdReward({ ...reward, logId: '001' }).requestBody).log_id, '001')
  assert.equal(JSON.parse(buildAdReward({ ...reward, logId: '0', logIdAsNumber: true }).requestBody).log_id, 0)
  assert.throws(() => buildAdReward({ ...reward, logId: '1e3', logIdAsNumber: true }), /非负整数/)
  assert.throws(() => buildAdReward({ ...reward, openId: ' ' }), /必填/)
  assert.throws(() => buildAdReward({ ...reward, ext: '奖'.repeat(3000) }), /8 KiB/)
})

test('lookup fails closed for production, missing or ambiguous orders', () => {
  const order = { appid: 'a1', gameOrderId: 'G1', env: 'test' }
  assert.equal(testOrderEnvironment([order], 'a1', 'G1'), 'test')
  assert.equal(testOrderEnvironment([{ ...order, env: 'review' }], 'a1', 'G1'), 'review')
  for (const items of [[], [order, order], [{ ...order, appid: 'a2' }], [{ ...order, gameOrderId: 'G2' }]]) {
    assert.throws(() => testOrderEnvironment(items, 'a1', 'G1'), /唯一匹配/)
  }
  for (const env of ['prod', '', 'unknown']) {
    assert.throws(() => testOrderEnvironment([{ ...order, env }], 'a1', 'G1'), /仅允许/)
  }
  for (const api of ['role_control', 'ad_reward']) {
    assert.equal(isProductionMutation(api, 'prod'), true)
    assert.equal(isProductionMutation(api, 'review'), false)
  }
  assert.equal(isProductionMutation('server_query', 'prod'), false)
})

const requestBody = JSON.stringify({ extension: '中文\n\'"`$变量‘’', extra: '"; exit 99' })
const headers = { 'Content-Type': 'application/json', 'x-app-id': 'a1', 'x-timestamp': '123', 'x-nonce': 'test', 'x-signature': 'test-signature' }

test('cURL keeps the snapshot body literal and header values unchanged', () => {
  const curl = formatPowerShellCurl({ url: 'http://localhost:8221/api/service/role/query/test', headers, requestBody })
  assert.ok(curl.startsWith("$requestBody = @'\n" + requestBody + "\n'@\n"))
  for (const [name, value] of Object.entries(headers)) assert.ok(curl.includes(`--header '${name}: ${value}'`))
  assert.ok(!curl.includes('appSecret'))
})

test('generated command sends the exact UTF-8 preview in Windows PowerShell', { skip: process.platform !== 'win32', timeout: 15000 }, async t => {
  let received
  const server = createServer(async (req, res) => {
    const chunks = []
    for await (const chunk of req) chunks.push(chunk)
    received = { method: req.method, url: req.url, headers: req.headers, body: Buffer.concat(chunks) }
    res.end('ok')
  })
  await new Promise((resolve, reject) => server.listen(0, '127.0.0.1', resolve).once('error', reject))
  t.after(() => server.close())
  const curl = formatPowerShellCurl({ url: `http://127.0.0.1:${server.address().port}/api/service/role/query/test`, headers, requestBody })
  await promisify(execFile)('powershell.exe', ['-NoProfile', '-NonInteractive', '-EncodedCommand', Buffer.from(curl, 'utf16le').toString('base64')], { timeout: 12000 })
  assert.equal(received?.method, 'POST')
  assert.equal(received.url, '/api/service/role/query/test')
  for (const [name, value] of Object.entries(headers)) assert.equal(received.headers[name.toLowerCase()], value)
  assert.deepEqual(received.body, Buffer.from(requestBody))
})
