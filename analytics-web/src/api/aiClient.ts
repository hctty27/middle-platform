import { apiBaseUrl, buildAuthHeaders, clearAuth } from '../auth/authStore'
import type { GlobalContextState } from '../types/analytics'

export interface AiStatusPayload {
  enabled: boolean
  configured: boolean
  model: string
  max_steps: number
  allowed_views: string[]
}

export interface AiChatTurn {
  role: 'user' | 'assistant'
  content: string
}

export interface AiToolEvidence {
  call_id: string
  artifact_id?: string
  tool_name: string
  title: string
  source_type?: 'standard_api' | 'semantic_sql'
  sql?: string
  params?: Record<string, unknown>
  duration_ms?: number
  row_count?: number
  truncated?: boolean
  columns?: string[]
  rows?: Array<Record<string, unknown>>
  error?: string
}

export interface AiChartSpec {
  artifact_id: string
  chart_type: 'bar' | 'line' | 'pie'
  title: string
  x_field: string
  y_fields: string[]
  y_labels: string[]
  rows: Array<Record<string, unknown>>
}

export interface AiStreamHandlers {
  onStatus?: (data: { step: number; phase: string; message: string }) => void
  onToolStart?: (data: { call_id: string; tool_name: string; title: string }) => void
  onToolResult?: (data: AiToolEvidence) => void
  onChart?: (data: AiChartSpec) => void
  onDelta?: (data: { content: string }) => void
  onDone?: (data: { total_steps: number; duration_ms: number; max_steps?: boolean }) => void
  onError?: (data: { message: string }) => void
}

export async function getAiStatus(): Promise<AiStatusPayload> {
  const path = '/api/analytics/v1/ai/status'
  const url = `${apiBaseUrl()}/v1/ai/status`
  const headers = await buildAuthHeaders({ method: 'GET', path, query: '', body: '' })
  const res = await fetch(url, { method: 'GET', headers })
  if (res.status === 401) {
    clearAuth()
    throw new Error('鉴权失败，请重新输入访问密钥')
  }
  const json = await res.json() as { code: number; message: string; data: AiStatusPayload }
  if (!res.ok || json.code !== 0) {
    throw new Error(json.message || '获取 AI 状态失败')
  }
  return json.data
}

export async function streamAiChat(
  params: {
    ctx: GlobalContextState
    history: AiChatTurn[]
    message: string
  },
  handlers: AiStreamHandlers,
  signal?: AbortSignal
): Promise<void> {
  const signPath = '/api/analytics/v1/ai/chat/stream'
  const url = `${apiBaseUrl()}/v1/ai/chat/stream`
  const body = JSON.stringify({
    context: {
      game_id: params.ctx.gameId,
      env: params.ctx.env || '',
      channel_app_ids: params.ctx.channelAppIds,
      server_ids: params.ctx.serverIds,
      start_date: params.ctx.dateRange[0],
      end_date: params.ctx.dateRange[1]
    },
    history: params.history,
    message: params.message
  })
  const authHeaders = await buildAuthHeaders({ method: 'POST', path: signPath, query: '', body })
  const res = await fetch(url, {
    method: 'POST',
    headers: {
      ...authHeaders,
      'Content-Type': 'application/json',
      Accept: 'text/event-stream'
    },
    body,
    signal
  })

  if (res.status === 401) {
    clearAuth()
    throw new Error('鉴权失败，请重新输入访问密钥')
  }
  if (!res.ok) {
    let msg = `请求失败（HTTP ${res.status}）`
    try {
      const json = await res.json() as { message?: string }
      if (json.message) msg = json.message
    } catch {
      // ignore parse failure
    }
    throw new Error(msg)
  }
  if (!res.body) {
    throw new Error('浏览器不支持流式读取响应')
  }

  const reader = res.body.getReader()
  const decoder = new TextDecoder('utf-8')
  let buffer = ''

  const dispatch = (eventName: string, rawData: string) => {
    if (!rawData) return
    let parsed: unknown
    try {
      parsed = JSON.parse(rawData)
    } catch {
      return
    }
    switch (eventName) {
      case 'status':
        handlers.onStatus?.(parsed as { step: number; phase: string; message: string })
        break
      case 'tool_start':
        handlers.onToolStart?.(parsed as { call_id: string; tool_name: string; title: string })
        break
      case 'tool_result':
        handlers.onToolResult?.(parsed as AiToolEvidence)
        break
      case 'chart':
        handlers.onChart?.(parsed as AiChartSpec)
        break
      case 'delta':
        handlers.onDelta?.(parsed as { content: string })
        break
      case 'done':
        handlers.onDone?.(parsed as { total_steps: number; duration_ms: number; max_steps?: boolean })
        break
      case 'error':
        handlers.onError?.(parsed as { message: string })
        break
    }
  }

  while (true) {
    const { done, value } = await reader.read()
    if (done) break
    buffer += decoder.decode(value, { stream: true })
    const blocks = buffer.split(/\r?\n\r?\n/)
    buffer = blocks.pop() ?? ''
    for (const block of blocks) {
      let eventName = 'message'
      const dataLines: string[] = []
      for (const line of block.split(/\r?\n/)) {
        if (line.startsWith('event:')) eventName = line.slice(6).trim()
        else if (line.startsWith('data:')) dataLines.push(line.slice(5).trim())
      }
      if (dataLines.length) dispatch(eventName, dataLines.join('\n'))
    }
  }
}
