import { datedFilter } from '../utils/filters.ts'
import { apiBaseUrl, buildAuthHeaders, authError } from '../auth/authStore'
import type { GlobalContextState } from '../types/analytics'

export type WorkspaceMode = 'disabled' | 'shared' | 'personal'

export interface AiStatusPayload {
  workspace_mode: WorkspaceMode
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
  original_sql?: string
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

async function fetchErrorDetail(res: Response): Promise<string> {
  try {
    const json = await res.clone().json() as { message?: unknown; error?: unknown }
    if (typeof json?.message === 'string' && json.message.trim()) return json.message.trim()
    if (typeof json?.error === 'string' && json.error.trim()) return json.error.trim()
  } catch {
    // ignore non-JSON body
  }
  return ''
}

export async function getAiStatus(signal?: AbortSignal): Promise<AiStatusPayload> {
  const path = '/api/analytics/v1/ai/status'
  const url = `${apiBaseUrl()}/v1/ai/status`
  const headers = await buildAuthHeaders({ method: 'GET', path, query: '', body: '' })
  const res = await fetch(url, { credentials: 'same-origin', method: 'GET', headers, signal })
  signal?.throwIfAborted()
  const detail = res.status === 403 ? await fetchErrorDetail(res) : ''
  const failure = authError(res.status, detail)
  if (failure) throw failure
  const json = await res.json() as { code: number; message: string; data: AiStatusPayload }
  if (!res.ok || json.code !== 0) {
    throw new Error(json.message || '获取 AI 状态失败')
  }
  // 老服务未声明工作区隔离模式时，不允许读写历史或钉选。
  const mode = json.data.workspace_mode
  return { ...json.data, workspace_mode: mode === 'personal' || mode === 'shared' ? mode : 'disabled' }
}

// 也拦截误粘贴的客户端配置和历史消息；不保存 Key 来做比对。
export function containsMcpKey(text: string): boolean {
  return /oap_[a-f0-9]{64}|oam_[A-Za-z0-9_-]{43}/.test(text)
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
  if (containsMcpKey(params.message) || params.history.some(turn => containsMcpKey(turn.content))) {
    throw new Error('请勿将 MCP Key 或含密钥的配置发送给 AI')
  }
  const signPath = '/api/analytics/v1/ai/chat/stream'
  const url = `${apiBaseUrl()}/v1/ai/chat/stream`
  const body = JSON.stringify({
    context: datedFilter(params.ctx),
    history: params.history,
    message: params.message
  })
  const authHeaders = await buildAuthHeaders({ method: 'POST', path: signPath, query: '', body })
  const res = await fetch(url, {
    credentials: 'same-origin',
    method: 'POST',
    headers: {
      ...authHeaders,
      'Content-Type': 'application/json',
      Accept: 'text/event-stream'
    },
    body,
    signal
  })
  signal?.throwIfAborted()

  const detail = res.status === 403 ? await fetchErrorDetail(res) : ''
  const failure = authError(res.status, detail)
  if (failure) throw failure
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
    let parsed: unknown
    try {
      parsed = JSON.parse(rawData)
    } catch {
      throw new Error('流式响应格式异常，生成未完成')
    }
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      throw new Error('流式响应格式异常，生成未完成')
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
      case 'done': {
        const data = parsed as { total_steps: number; duration_ms: number; max_steps?: boolean }
        if (!Number.isFinite(data.duration_ms) || !Number.isFinite(data.total_steps)) {
          throw new Error('流式结束事件无效，生成未完成')
        }
        handlers.onDone?.(data)
        return true
      }
      case 'error': {
        const message = (parsed as { message?: string }).message || '生成未完成'
        handlers.onError?.({ message })
        throw new Error(message)
      }
    }
    return false
  }

  try {
    while (true) {
      const { done, value } = await reader.read()
      signal?.throwIfAborted()
      if (done) throw new Error('流式响应提前结束，未收到 done 事件，生成未完成')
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
        signal?.throwIfAborted()
        if (dataLines.length && dispatch(eventName, dataLines.join('\n'))) return
      }
    }
  } finally {
    void reader.cancel().catch(() => {})
  }
}
