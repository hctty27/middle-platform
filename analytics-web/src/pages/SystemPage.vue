<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { userApi, type AuditLog } from '../api/authClient'
import { extractErrorMessage } from '../api/client'
import { can, currentUser, roleLabels, type Role, type User } from '../auth/authStore'
import type { GameOption } from '../types/analytics'

const props = defineProps<{ games: GameOption[] }>()
const emit = defineEmits<{ (e: 'session-changed'): void }>()
const tab = ref<'users' | 'logs'>('users')
const users = ref<User[]>([])
const logs = ref<AuditLog[]>([])
const loading = ref(false)
const error = ref('')
const keyword = ref('')
const status = ref<User['status'] | 'all' | 'banned' | 'resigned'>('all')
const roleFilter = ref<Role | 'all'>('all')
const statusLabels = { pending: '待授权', active: '已启用', disabled: '已禁用' }
const ssoLabels = { normal: '正常', banned: '已封禁', resigned: '已离职' }
const roleHints: Record<Role, string> = {
  viewer: '查看参考看板、监控规则和告警历史。',
  operator: '可管理监控规则、导出汇总报表和使用 AI。',
  super_admin: '还可管理账号、MCP 和通知渠道，并导出明细底表。'
}
const actionLabels: Record<string, string> = {
  login: '登录', logout: '退出登录', login_denied: '登录被拒绝', permissions: '分配权限',
  status: '修改状态', revoke: '强制退出', user_banned: 'SSO 停用'
}
function auditDetail(log: AuditLog) {
  if (log.action === 'permissions') {
    try {
      const grant = JSON.parse(log.detail) as User
      return `${grant.role && roleLabels[grant.role]} · ${gameScope(grant)}`
    } catch { return log.detail }
  }
  if (log.action === 'user_banned') return ssoLabels[log.detail as User['sso_status']] || log.detail
  return statusLabels[log.detail as User['status']] || log.detail || '—'
}
const pendingCount = computed(() => users.value.filter(u => u.status === 'pending' && u.sso_status === 'normal').length)
const filteredUsers = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  return users.value.filter(u => (status.value === 'all' || (u.sso_status === 'normal' ? u.status : u.sso_status) === status.value)
    && (roleFilter.value === 'all' || roleFilter.value === u.role)
    && `${u.name} ${u.username} ${u.sso_user_id}`.toLowerCase().includes(q))
})
const gameNames = computed(() => new Map(props.games.map(g => [g.id, g.name])))
function gameScope(user: User) {
  if (user.all_games) return '全部游戏'
  return user.allowed_game_ids?.map(id => gameNames.value.get(id) || `游戏 #${id}`).join('、') || '未分配'
}

const clock = new Intl.DateTimeFormat('zh-CN', {
  timeZone: 'Asia/Shanghai', dateStyle: 'short', timeStyle: 'medium', hour12: false
})
function formatTime(raw: string) {
  if (!raw) return '—'
  const date = new Date(raw)
  return Number.isNaN(date.getTime()) ? raw : clock.format(date)
}

let request = 0
async function reload() {
  if (!can('users.manage')) return
  const seq = ++request
  loading.value = true
  error.value = ''
  try {
    if (tab.value === 'users') {
      const result = await userApi.list()
      if (seq === request) users.value = result.users ?? []
    } else {
      const result = await userApi.audits()
      if (seq === request) logs.value = result.logs ?? []
    }
  } catch (err) {
    if (seq === request) error.value = extractErrorMessage(err, '加载失败，请刷新重试')
  } finally {
    if (seq === request) loading.value = false
  }
}
onMounted(reload)
watch(tab, reload)
defineExpose({ reload })

const editing = ref<User | null>(null)
const saving = ref(false)
const form = reactive({ role: 'viewer' as Role, scope: 'selected' as 'selected' | 'all' | 'none', allowed_game_ids: [] as number[] })
function openEditor(user: User) {
  form.role = user.role || 'viewer'
  form.scope = user.all_games ? 'all' : user.role && !user.allowed_game_ids?.length ? 'none' : 'selected'
  form.allowed_game_ids = [...(user.allowed_game_ids ?? [])]
  editing.value = user
}

async function apply(user: User, perform: () => Promise<unknown>, message: string) {
  if (saving.value || !can('users.manage')) return
  saving.value = true
  try {
    await perform()
    editing.value = null
    ElMessage.success(message)
    if (user.id === currentUser.value?.id) emit('session-changed')
    else await reload()
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '操作失败'))
  } finally {
    saving.value = false
  }
}

function savePermissions() {
  const user = editing.value
  if (!user) return
  const allGames = form.role === 'super_admin' || form.scope === 'all'
  if (!allGames && form.scope === 'selected' && !form.allowed_game_ids.length) {
    ElMessage.warning('请选择至少一款游戏，或选择“不分配”')
    return
  }
  const payload = {
    role: form.role, all_games: allGames,
    allowed_game_ids: allGames || form.scope === 'none' ? [] : [...form.allowed_game_ids]
  }
  void apply(user, () => userApi.permissions(user.id, payload), user.status === 'pending' ? '已授权并启用账号' : '权限已更新')
}

async function confirmAction(user: User, action: 'active' | 'disabled' | 'revoke') {
  const label = { active: '启用', disabled: '禁用', revoke: '强制退出' }[action]
  const effect = {
    active: '账号将按已分配的角色和游戏范围访问工作台。',
    disabled: '禁用后，该账号将无法访问工作台，已创建的 MCP 密钥也将停用。',
    revoke: '该账号的现有会话将失效，再次访问时需重新登录。'
  }[action]
  try {
    await ElMessageBox.confirm(`确认${label}「${user.name || user.username}」（SSO ID ${user.sso_user_id}）？${effect}`, label, {
      type: 'warning', confirmButtonText: label, cancelButtonText: '取消'
    })
  } catch {
    return
  }
  await apply(user, () => action === 'revoke' ? userApi.revoke(user.id) : userApi.status(user.id, action), `已${label}`)
}
</script>

<template>
  <div class="aw-fill-col system-page">
    <div class="aw-toolbar">
      <div class="aw-tabs">
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': tab === 'users' }" @click="tab = 'users'">用户权限</button>
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': tab === 'logs' }" @click="tab = 'logs'">操作日志</button>
      </div>
      <el-button v-if="tab === 'users' && pendingCount" link type="primary" size="small" @click="status = 'pending'; keyword = ''; roleFilter = 'all'">
        查看待授权账号（{{ pendingCount }}）
      </el-button>
    </div>
    <el-alert v-if="error" type="error" :closable="false" :title="error" />
    <section v-else-if="tab === 'users'" class="aw-panel aw-panel--compact aw-panel-fill">
      <div class="aw-panel-head">
        <div class="aw-panel-title">用户列表（{{ filteredUsers.length }} / {{ users.length }}）</div>
        <div class="aw-toolbar">
          <el-select v-model="roleFilter" size="small" aria-label="角色" style="width: 120px;">
            <el-option value="all" label="全部角色" />
            <el-option v-for="(label, role) in roleLabels" :key="role" :value="role" :label="label" />
          </el-select>
          <el-select v-model="status" size="small" aria-label="账号状态" style="width: 110px;">
            <el-option value="all" label="全部状态" />
            <el-option v-for="(label, code) in statusLabels" :key="code" :value="code" :label="label" />
            <el-option value="banned" label="已封禁" />
            <el-option value="resigned" label="已离职" />
          </el-select>
          <el-input v-model="keyword" clearable size="small" placeholder="搜索姓名 / 用户名 / SSO ID" style="width: 220px;" />
        </div>
      </div>
      <div class="aw-panel-body aw-table-fill">
        <el-table v-loading="loading" :data="filteredUsers" height="100%" size="small" stripe>
          <el-table-column label="用户 / SSO ID" min-width="180">
            <template #default="{ row }: { row: User }">
              <strong>{{ row.name || row.username }}</strong>
              <span v-if="row.id === currentUser?.id" class="self">（本人）</span>
              <div class="aw-panel-sub aw-num">{{ row.username }} · {{ row.sso_user_id }}</div>
            </template>
          </el-table-column>
          <el-table-column label="账号状态" width="104">
            <template #default="{ row }: { row: User }">
              <span v-if="row.sso_status !== 'normal'" class="blocked">SSO {{ ssoLabels[row.sso_status] }}</span>
              <span v-else class="aw-status-pill" :class="{ 'is-ok': row.status === 'active', 'is-muted': row.status === 'disabled', pending: row.status === 'pending' }">{{ statusLabels[row.status] }}</span>
            </template>
          </el-table-column>
          <el-table-column label="角色" width="104">
            <template #default="{ row }: { row: User }">{{ row.role ? roleLabels[row.role] : '未分配' }}</template>
          </el-table-column>
          <el-table-column label="游戏范围" min-width="160" show-overflow-tooltip>
            <template #default="{ row }">{{ gameScope(row) }}</template>
          </el-table-column>
          <el-table-column label="最近登录" width="178">
            <template #default="{ row }"><span class="aw-num">{{ formatTime(row.last_login_at) }}</span></template>
          </el-table-column>
          <el-table-column label="操作" width="206" fixed="right">
            <template #default="{ row }">
              <div class="aw-actions">
                <el-button link type="primary" size="small" :disabled="saving || loading || row.sso_status !== 'normal'" @click="openEditor(row)">{{ row.status === 'pending' ? '授权' : '修改权限' }}</el-button>
                <el-button v-if="row.status === 'disabled'" link type="primary" size="small" :disabled="saving || loading || !row.role || row.sso_status !== 'normal'" @click="confirmAction(row, 'active')">启用</el-button>
                <el-button v-else link type="danger" size="small" :disabled="saving || loading || row.sso_status !== 'normal'" @click="confirmAction(row, 'disabled')">禁用</el-button>
                <el-button link size="small" :disabled="saving || loading" @click="confirmAction(row, 'revoke')">强制退出</el-button>
              </div>
            </template>
          </el-table-column>
          <template #empty>{{ users.length ? '没有匹配的账号，请调整搜索词或状态' : '用户首次通过 SSO 登录后会出现在这里' }}</template>
        </el-table>
      </div>
    </section>
    <section v-else class="aw-panel aw-panel--compact aw-panel-fill">
      <div class="aw-panel-head"><div class="aw-panel-title">操作日志（{{ logs.length }}）</div></div>
      <div class="aw-panel-body aw-table-fill">
        <el-table v-loading="loading" :data="logs" height="100%" size="small" stripe empty-text="暂无操作日志">
          <el-table-column label="操作时间" width="180">
            <template #default="{ row }"><span class="aw-num">{{ formatTime(row.created_at) }}</span></template>
          </el-table-column>
          <el-table-column prop="actor" label="操作人" min-width="130" />
          <el-table-column label="操作" min-width="140">
            <template #default="{ row }">{{ actionLabels[row.action] || row.action }}</template>
          </el-table-column>
          <el-table-column prop="target_sso_id" label="目标 SSO ID" width="125" />
          <el-table-column label="详情" min-width="240" show-overflow-tooltip>
            <template #default="{ row }">{{ auditDetail(row) }}</template>
          </el-table-column>
        </el-table>
      </div>
    </section>

    <el-dialog :model-value="!!editing" :title="editing?.status === 'pending' ? '授权并启用账号' : '修改权限'" width="min(480px, 94vw)"
      :close-on-click-modal="false" :close-on-press-escape="!saving" :show-close="!saving" @close="editing = null">
      <el-form v-if="editing" label-width="82px" :disabled="saving">
        <el-form-item label="账号">
          <strong>{{ editing.name || editing.username }}（SSO ID {{ editing.sso_user_id }}）</strong>
        </el-form-item>
        <el-form-item label="角色">
          <el-select v-model="form.role">
            <el-option v-for="(label, role) in roleLabels" :key="role" :value="role" :label="label" />
          </el-select>
          <div class="aw-panel-sub">{{ roleHints[form.role] }}</div>
        </el-form-item>
        <el-form-item v-if="form.role === 'super_admin'" label="游戏范围">超级管理员可访问全部游戏</el-form-item>
        <el-form-item v-else label="游戏范围">
          <el-radio-group v-model="form.scope" size="small">
            <el-radio-button value="selected">指定游戏</el-radio-button>
            <el-radio-button value="all">全部游戏</el-radio-button>
            <el-radio-button value="none">不分配</el-radio-button>
          </el-radio-group>
          <el-select v-if="form.scope === 'selected'" v-model="form.allowed_game_ids" multiple filterable placeholder="搜索并选择游戏" class="game-picker">
            <el-option v-for="game in games" :key="game.id" :value="game.id" :label="`${game.name} (#${game.id})`" />
          </el-select>
        </el-form-item>
        <el-alert v-if="editing.role === 'super_admin' && form.role !== 'super_admin'" type="warning" :closable="false" title="降低超级管理员权限将停用该账号创建的 MCP 密钥。" />
      </el-form>
      <template #footer>
        <el-button :disabled="saving" @click="editing = null">取消</el-button>
        <el-button type="primary" :loading="saving" @click="savePermissions">{{ editing?.status === 'pending' ? '授权并启用' : '保存权限' }}</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.system-page .aw-panel-head { flex-wrap: wrap; }
.pending { color: #92400e; background: var(--aw-warn-soft); }
.self { color: var(--aw-accent); }
.blocked { color: var(--aw-danger); }
.game-picker { margin-top: 8px; }
@media (max-width: 820px) {
  .system-page .aw-panel-fill { flex: none; height: 70vh; }
}
</style>
