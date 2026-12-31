export interface RequestSnapshot {
  url: string
  headers: Record<string, string>
  requestBody: string
}

interface AdRewardInput {
  openId: string
  adUnitId: string
  logId: string
  logIdAsNumber: boolean
  serverId: string
  ext: string
}

export function buildAdReward(input: AdRewardInput) {
  const { openId, adUnitId, logId, logIdAsNumber, serverId, ext } = input
  if (!openId.trim() || !adUnitId.trim()) throw new Error('open_id 和 ad_unit_id 必填')
  const body = { open_id: openId, ad_unit_id: adUnitId, ...(serverId && { server_id: serverId }), ...(ext && { ext }) }
  let requestBody = JSON.stringify(body)
  if (logId !== '') {
    if (logIdAsNumber && !/^(0|[1-9]\d*)$/.test(logId)) {
      throw new Error('数字类型的 log_id 必须是非负整数，且不能有前导零')
    }
    // Keep large integer IDs as exact JSON digits instead of converting to Number.
    requestBody = requestBody.slice(0, -1) + ',"log_id":' + (logIdAsNumber ? logId : JSON.stringify(logId)) + '}'
  }
  if (new TextEncoder().encode(requestBody).byteLength > 8 * 1024) throw new Error('请求 Body 超过 8 KiB')
  return { requestBody, signatureValues: [openId, adUnitId, logId, serverId, ext] }
}

export function isProductionMutation(api: string, env: string): boolean {
  return env === 'prod' && (api === 'role_control' || api === 'ad_reward')
}

interface OrderLookup {
  appid: string
  gameOrderId: string
  env: string
}

export function testOrderEnvironment(items: OrderLookup[], appid: string, gameOrderId: string): string {
  const [order] = items
  if (items.length !== 1 || !order || order.appid !== appid || order.gameOrderId !== gameOrderId) {
    throw new Error('未找到唯一匹配的订单，请核对游戏、渠道和游戏订单号')
  }
  if (order.env !== 'test' && order.env !== 'review') throw new Error('仅允许为测试或历史提审订单生成签名')
  return order.env
}

export function formatPowerShellCurl({ url, headers, requestBody }: RequestSnapshot): string {
  const quote = (value: string) => "'" + value.replace(/['\u2018-\u201b]/g, char => char + char) + "'"
  return [
    "$requestBody = @'",
    requestBody,
    "'@",
    '$requestFile = [System.IO.Path]::GetTempFileName()',
    'try {',
    '  [System.IO.File]::WriteAllText($requestFile, $requestBody, [System.Text.UTF8Encoding]::new($false))',
    `  curl.exe --request POST --url ${quote(url)} \``,
    ...Object.entries(headers).map(([name, value]) => `    --header ${quote(name + ': ' + value)} \``),
    "    --data-binary ('@' + $requestFile)",
    '} finally {',
    '  Remove-Item -LiteralPath $requestFile',
    '}'
  ].join('\n')
}
