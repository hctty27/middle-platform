import { apiClient, unwrap } from './client'
import type { ChatRecord } from '../components/chat/types'

export interface ChatListParams {
  gameId: number
  env: 'prod' | 'test' | 'all'
  regionIds?: string
  serverGroupIds?: string
  channelAppIds?: string
  serverIds?: string
  serverRanges?: string
  chatTypes?: string
  openId?: string
  roleId?: string
  peerRoleId?: string
  roleName?: string
  ip?: string
  serverId?: string
  serverIdMin?: string
  serverIdMax?: string
  keyword?: string
  includeRecipient?: boolean
  startTime?: string
  endTime?: string
  cursor?: string
  afterCursor?: string
  limit?: number
}

export interface ChatHistoryPage {
  items: ChatRecord[]
  nextCursor: string
  syncCursor?: string
}

export interface ChatLivePage {
  items: ChatRecord[]
  afterCursor: string
}

export const chatApi = {
  getStatus: (signal?: AbortSignal) =>
    unwrap<{ role_chat_enabled: boolean }>(apiClient.get('/v1/chat/status', { signal })),
  listRecords: (params: ChatListParams, signal?: AbortSignal) =>
    unwrap<ChatHistoryPage>(apiClient.get('/v1/chat/records', { params, signal })),
  pollRecords: (params: ChatListParams, signal?: AbortSignal) =>
    unwrap<ChatLivePage>(apiClient.get('/v1/chat/records', { params, signal })),
  getContext: (
    id: string,
    params: { gameId: number; env: 'prod' | 'test'; channelAppId: number; eventTimeMs: number },
    signal?: AbortSignal
  ) =>
    unwrap<{ items: ChatRecord[] }>(
      apiClient.get(`/v1/chat/records/${encodeURIComponent(id)}/context`, { params, signal })
    ),
  exportCSV: async (params: ChatListParams): Promise<Blob> => {
    const res = await apiClient.get<Blob>('/v1/chat/records/export', {
      params,
      responseType: 'blob',
      timeout: 25000
    })
    const ct = String(res.headers['content-type'] || '')
    if (ct.includes('application/json')) {
      const parsed = JSON.parse(await res.data.text()) as { message?: string }
      throw new Error(parsed.message || '导出聊天记录失败')
    }
    return res.data
  }
}
