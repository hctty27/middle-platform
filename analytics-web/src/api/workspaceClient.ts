import { apiBaseUrl, buildAuthHeaders, clearAuth } from '../auth/authStore'
import type { GlobalContextState } from '../types/analytics'
import type { AiChartSpec, AiToolEvidence } from './aiClient'

export interface PinnedChartSpec {
  chart_type: 'bar' | 'line' | 'pie'
  title: string
  x_field: string
  y_fields: string[]
  y_labels: string[]
}

export interface PinnedQueryPayload {
  sql?: string
  params?: Record<string, unknown>
  chart?: PinnedChartSpec
}

export interface PinnedCard {
  id: number
  owner_subject: string
  game_id: number
  title: string
  description: string
  source_type: 'standard_api' | 'semantic_sql'
  tool_name: string
  payload: PinnedQueryPayload
  created_at: string
  updated_at: string
}

export interface PinnedRunResult {
  card: PinnedCard
  artifact: AiToolEvidence
  chart: AiChartSpec | null
}

export interface AiSessionMeta {
  id: string
  owner_subject: string
  game_id: number
  title: string
  updated_at: string
}

export interface AiSessionDetail {
  id: string
  owner_subject: string
  game_id: number
  title: string
  context: Record<string, unknown>
  messages: unknown[]
  created_at: string
  updated_at: string
}

async function wsRequest<T>(method: string, subPath: string, query = '', bodyObj?: unknown): Promise<T> {
  const signPath = `/api/analytics/v1/workspace${subPath}`
  const fullUrl = `${apiBaseUrl()}/v1/workspace${subPath}${query ? `?${query}` : ''}`
  const body = bodyObj !== undefined ? JSON.stringify(bodyObj) : ''
  const headers = await buildAuthHeaders({ method, path: signPath, query, body })
  if (body) headers['Content-Type'] = 'application/json'
  const res = await fetch(fullUrl, { method, headers, body: body || undefined })
  if (res.status === 401) {
    clearAuth()
    throw new Error('鉴权失败，请重新输入访问密钥')
  }
  const json = await res.json() as { code: number; message: string; data: T }
  if (!res.ok || json.code !== 0) {
    throw new Error(json.message || `工作区请求失败（HTTP ${res.status}）`)
  }
  return json.data
}

export const workspaceApi = {
  listPinned: (gameId: number) =>
    wsRequest<{ items: PinnedCard[] }>('GET', '/pinned', `game_id=${gameId}`),
  createPinned: (body: {
    game_id: number
    title: string
    description?: string
    source_type: 'standard_api' | 'semantic_sql'
    tool_name: string
    payload: PinnedQueryPayload
  }) => wsRequest<PinnedCard>('POST', '/pinned', '', body),
  deletePinned: (id: number) =>
    wsRequest<{ deleted: boolean }>('DELETE', `/pinned/${id}`),
  runPinned: (id: number, ctx: GlobalContextState) =>
    wsRequest<PinnedRunResult>('POST', `/pinned/${id}/run`, '', {
      game_id: ctx.gameId,
      env: ctx.env || '',
      channel_app_ids: ctx.channelAppIds,
      server_ids: ctx.serverIds,
      start_date: ctx.dateRange[0],
      end_date: ctx.dateRange[1]
    }),
  listSessions: (gameId: number) =>
    wsRequest<{ items: AiSessionMeta[] }>('GET', '/sessions', `game_id=${gameId}`),
  getSession: (id: string) =>
    wsRequest<AiSessionDetail>('GET', `/sessions/${encodeURIComponent(id)}`),
  saveSession: (id: string, body: {
    game_id: number
    title: string
    context: Record<string, unknown>
    messages: unknown[]
  }) => wsRequest<{ saved: boolean; id: string }>('PUT', `/sessions/${encodeURIComponent(id)}`, '', body),
  deleteSession: (id: string) =>
    wsRequest<{ deleted: boolean }>('DELETE', `/sessions/${encodeURIComponent(id)}`)
}
