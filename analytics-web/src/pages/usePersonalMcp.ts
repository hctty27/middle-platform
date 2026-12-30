import { reactive, watch } from 'vue'
import { authMode, can, currentUser } from '../auth/authStore'
import { mcpMonitorApi } from '../api/mcpMonitorClient'
import type { PersonalMcpPayload } from '../types/mcpMonitor'

// 每次进入数据中心独立创建。仅由「我的 MCP」标签触发领取，不监听游戏、登录或元数据变化。
export function usePersonalMcp(isOpen: () => boolean, hasGames: () => boolean) {
  const state = reactive({
    key: null as PersonalMcpPayload['key'] | null,
    rawKey: '',
    busy: false,
    sqlEnabled: false,
    notice: ''
  })
  let revision = 0

  function leave() {
    ++revision
    state.rawKey = ''
    state.key = null
    state.busy = false
    state.notice = ''
  }

  async function load(confirmReset?: () => Promise<boolean>) {
    if (!isOpen() || state.busy || authMode() !== 'sso' || !can('dashboard.read')) return
    const user = currentUser.value
    if (!user) return
    const prefix = state.key?.enabled && state.key.key_prefix
    if (confirmReset && !prefix) return
    const request = ++revision
    const active = () => request === revision && user === currentUser.value && can('dashboard.read')
    const allowed = () => (user.all_games || !!user.allowed_game_ids?.length) && hasGames()
    state.busy = true
    try {
      if (confirmReset && !(await confirmReset())) return
      if (!active()) return
      state.rawKey = ''
      state.key = null
      state.notice = ''
      if (!allowed()) {
        state.notice = '暂无可访问的游戏，请联系管理员分配游戏后刷新。'
        return
      }
      const guide = await mcpMonitorApi.getSchemaGuide()
      if (!active()) return
      if (guide.mcp_enabled !== true) {
        state.notice = 'MCP 服务未开启，请联系管理员。'
        return
      }
      if (!allowed()) {
        state.notice = '暂无可访问的游戏，请刷新后重试。'
        return
      }
      const result = confirmReset && prefix ? await mcpMonitorApi.resetMyKey(prefix) : await mcpMonitorApi.myKey()
      if (!active() || !allowed()) return
      state.sqlEnabled = guide.semantic_sql_enabled === true
      state.key = result.key
      if (result.key.enabled) state.rawKey = result.raw_key || ''
    } catch {
      if (active()) state.notice = `${confirmReset ? '重置' : '获取'}个人 MCP Key 失败，请刷新确认最新状态。`
    } finally {
      if (request === revision) state.busy = false
    }
  }

  watch(isOpen, (open, _, onCleanup) => {
    if (!open) {
      leave()
      return
    }
    onCleanup(leave)
    void load()
  }, { flush: 'sync' })

  return { state, load, leave }
}
