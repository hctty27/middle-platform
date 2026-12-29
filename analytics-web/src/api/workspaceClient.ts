import { datedFilter } from '../utils/filters.ts'
import { apiBaseUrl, buildAuthHeaders, authError } from '../auth/authStore'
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

async function wsRequest<T>(method: string, subPath: string, signal?: AbortSignal, query = '', bodyObj?: unknown): Promise<T> {
  const signPath = `/api/analytics/v1/workspace${subPath}`
  const fullUrl = `${apiBaseUrl()}/v1/workspace${subPath}${query ? `?${query}` : ''}`
  const body = bodyObj !== undefined ? JSON.stringify(bodyObj) : ''
  if (method === 'PUT' && new TextEncoder().encode(body).byteLength > 1024 * 1024) {
    throw new Error('会话超过 1 MiB 限制，请下载完整对话后新建会话')
  }
  const headers = await buildAuthHeaders({ method, path: signPath, query, body })
  if (body) headers['Content-Type'] = 'application/json'
  const res = await fetch(fullUrl, { credentials: 'same-origin', method, headers, body: body || undefined, signal })
  signal?.throwIfAborted()
  let detail = ''
  if (res.status === 403) {
    try {
      const payload = await res.clone().json() as { message?: unknown; error?: unknown }
      if (typeof payload?.message === 'string' && payload.message.trim()) detail = payload.message.trim()
      else if (typeof payload?.error === 'string' && payload.error.trim()) detail = payload.error.trim()
    } catch {
      // ignore non-JSON body
    }
  }
  const failure = authError(res.status, detail)
  if (failure) throw failure
  const json = await res.json() as { code: number; message: string; data: T }
  if (!res.ok || json.code !== 0) {
    throw new Error(json.message || `工作区请求失败（HTTP ${res.status}）`)
  }
  return json.data
}

export const workspaceApi = {
  listPinned: (gameId: number, signal?: AbortSignal) =>
    wsRequest<{ items: PinnedCard[] }>('GET', '/pinned', signal, `game_id=${gameId}`),
  createPinned: (body: {
    game_id: number
    title: string
    description?: string
    source_type: 'standard_api' | 'semantic_sql'
    tool_name: string
    payload: PinnedQueryPayload
  }, signal?: AbortSignal) => wsRequest<PinnedCard>('POST', '/pinned', signal, '', body),
  deletePinned: (id: number, gameId: number, signal?: AbortSignal) =>
    wsRequest<{ deleted: boolean }>('DELETE', `/pinned/${id}`, signal, `game_id=${gameId}`),
  runPinned: (id: number, ctx: GlobalContextState, signal?: AbortSignal) =>
    wsRequest<PinnedRunResult>('POST', `/pinned/${id}/run`, signal, '', datedFilter(ctx)),
  listSessions: (gameId: number, signal?: AbortSignal) =>
    wsRequest<{ items: AiSessionMeta[] }>('GET', '/sessions', signal, `game_id=${gameId}`),
  getSession: (id: string, gameId: number, signal?: AbortSignal) =>
    wsRequest<AiSessionDetail>('GET', `/sessions/${encodeURIComponent(id)}`, signal, `game_id=${gameId}`),
  saveSession: (id: string, body: {
    game_id: number
    title: string
    context: Record<string, unknown>
    messages: unknown[]
  }, signal?: AbortSignal) => wsRequest<{ saved: boolean; id: string }>('PUT', `/sessions/${encodeURIComponent(id)}`, signal, '', body),
  deleteSession: (id: string, gameId: number, signal?: AbortSignal) =>
    wsRequest<{ deleted: boolean }>('DELETE', `/sessions/${encodeURIComponent(id)}`, signal, `game_id=${gameId}`)
}
