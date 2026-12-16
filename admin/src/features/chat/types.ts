export type ChatType = 'private' | 'family' | 'local' | 'cross_server'

export interface ChannelAppSummary {
  id: number
  code: string
  name: string
  status: number
  config: string
}

export interface ChatRecord {
  id: string
  channelAppId: number
  channelAppCode: string
  channelAppName: string
  env: 'prod' | 'test'
  eventTimeMs: number
  chatType: ChatType
  content: string
  messageId?: string
  senderOpenId: string
  senderRoleId: string
  senderRoleName: string
  senderServerId: string
  senderServerNum?: number
  senderServerName: string
  senderRoleLevel: number
  senderVipLevel: number
  senderRechargeCent?: number
  senderIp?: string
  recipientOpenId?: string
  recipientRoleId?: string
  recipientRoleName?: string
  recipientServerId?: string
  recipientServerName?: string
  familyId?: string
  familyName?: string
  createdAt: string
}

export interface ChatRecordDetail extends ChatRecord {
  rawData: unknown
}

export interface ChatBatchDivider {
  afterRecordId: string
  count: number
  arrivedAt: number
}

export type HighlightKind = 'plain' | 'keyword' | 'watchword'

export interface HighlightSegment {
  text: string
  kind: HighlightKind
}

export interface ChatTypeMeta {
  value: ChatType
  label: string
  accent: string
  bg: string
  border: string
}

export const CHAT_TYPE_LIST: ChatTypeMeta[] = [
  { value: 'private', label: '私聊', accent: '#b45309', bg: '#fffbeb', border: '#fde68a' },
  { value: 'family', label: '帮派', accent: '#6d28d9', bg: '#f5f3ff', border: '#ddd6fe' },
  { value: 'local', label: '本服', accent: '#1d4ed8', bg: '#eff6ff', border: '#bfdbfe' },
  { value: 'cross_server', label: '跨服', accent: '#0f766e', bg: '#f0fdfa', border: '#99f6e4' }
]

const CHAT_TYPE_MAP = new Map<string, ChatTypeMeta>(CHAT_TYPE_LIST.map(item => [item.value, item]))

export function getChatTypeMeta(chatType: string): ChatTypeMeta {
  return CHAT_TYPE_MAP.get(chatType) ?? {
    value: 'local',
    label: chatType,
    accent: '#475569',
    bg: '#f8fafc',
    border: '#e2e8f0'
  }
}

const beijingPartsFormatter = new Intl.DateTimeFormat('en-CA', {
  timeZone: 'Asia/Shanghai',
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hourCycle: 'h23'
})

export function formatBeijingDateTime(input: number | string | Date): string {
  const date = input instanceof Date ? input : new Date(input)
  if (Number.isNaN(date.getTime())) return ''
  const parts = beijingPartsFormatter.formatToParts(date)
  const get = (type: string) => parts.find(p => p.type === type)?.value ?? '00'
  return `${get('year')}-${get('month')}-${get('day')} ${get('hour')}:${get('minute')}:${get('second')}`
}

export function formatBeijingTimeOnly(input: number | string | Date): string {
  return formatBeijingDateTime(input).slice(11)
}

export function formatBeijingDateOnly(input: number | string | Date): string {
  return formatBeijingDateTime(input).slice(0, 10)
}

export function beijingInputToUTC(value: string): string {
  return new Date(value.replace(' ', 'T') + '+08:00').toISOString()
}

export function createQuickRange(minutes: number): [string, string] {
  const end = new Date()
  const start = new Date(end.getTime() - minutes * 60 * 1000)
  return [formatBeijingDateTime(start), formatBeijingDateTime(end)]
}

export function createTodayRange(): [string, string] {
  const today = formatBeijingDateOnly(new Date())
  return [`${today} 00:00:00`, `${today} 23:59:59`]
}

export function formatRechargeYuan(cent?: number): string {
  if (cent === undefined || cent === null || cent <= 0) return ''
  const yuan = cent / 100
  return Number.isInteger(yuan) ? `¥${yuan}` : `¥${yuan.toFixed(2)}`
}

export function isChatArchiveEnabled(rawConfig: string): boolean {
  try {
    const parsed = JSON.parse(rawConfig) as {
      eventArchive?: {
        enabled?: unknown
        mode?: unknown
        eventTypes?: unknown
      }
    }
    const archive = parsed.eventArchive
    if (!archive || archive.enabled !== true) return false
    if (archive.mode === 'all') return true
    return Array.isArray(archive.eventTypes) && archive.eventTypes.includes('role_chat')
  } catch {
    return false
  }
}

function escapeRegExp(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

export function splitHighlightedSegments(
  content: string,
  keyword: string,
  watchwords: string[]
): HighlightSegment[] {
  const cleanWatchwords = watchwords.map(w => w.trim()).filter(Boolean)
  const cleanKeyword = keyword.trim()
  if (!cleanKeyword && cleanWatchwords.length === 0) {
    return [{ text: content, kind: 'plain' }]
  }

  const watchLower = new Set(cleanWatchwords.map(w => w.toLowerCase()))
  const tokens = [...cleanWatchwords]
  if (cleanKeyword) tokens.push(cleanKeyword)
  // Match longer tokens first so overlapping phrases highlight cleanly.
  tokens.sort((a, b) => b.length - a.length)

  const regex = new RegExp(`(${tokens.map(escapeRegExp).join('|')})`, 'gi')
  const segments: HighlightSegment[] = []
  let lastIndex = 0
  let match: RegExpExecArray | null

  while ((match = regex.exec(content)) !== null) {
    if (match.index > lastIndex) {
      segments.push({ text: content.slice(lastIndex, match.index), kind: 'plain' })
    }
    const matched = match[0]
    const lower = matched.toLowerCase()
    const isWatch = watchLower.has(lower) || cleanWatchwords.some(w => lower.includes(w.toLowerCase()))
    segments.push({ text: matched, kind: isWatch ? 'watchword' : 'keyword' })
    lastIndex = regex.lastIndex
  }
  if (lastIndex < content.length) {
    segments.push({ text: content.slice(lastIndex), kind: 'plain' })
  }
  return segments.length ? segments : [{ text: content, kind: 'plain' }]
}

export function hasWatchwordHit(content: string, watchwords: string[]): boolean {
  const lower = content.toLowerCase()
  return watchwords.some(word => {
    const clean = word.trim().toLowerCase()
    return clean !== '' && lower.includes(clean)
  })
}
