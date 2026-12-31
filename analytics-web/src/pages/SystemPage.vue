<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox, type TreeInstance } from 'element-plus'
import { userApi, type AuditLog } from '../api/authClient'
import { extractErrorMessage } from '../api/client'
import {
  ALL_FEATURES, can, currentUser, daysUntilExpiry, DEFAULT_MAX_LOOKBACK_DAYS, effectiveFeatures, featureLabels,
  formatExpiresAt, formatLookbackDays, formatUserAccess, isDateBeforeMin, MAX_ALLOWED_LOOKBACK_DAYS, permissionGrant,
  type Feature, type User
} from '../auth/authStore'
import { checkedScopes, describeGrant, scopeTree, selectedScopes, toggleScope, type ScopeNode } from '../auth/dataScopes'
import type { ScopeOptions } from '../types/analytics'
import { shanghaiDateString } from '../utils/format'

const props = defineProps<ScopeOptions>()
const emit = defineEmits<{ (e: 'session-changed'): void }>()
const tab = ref<'users' | 'logs'>('users')
const users = ref<User[]>([])
const logs = ref<AuditLog[]>([])
const loading = ref(false)
const error = ref('')
const keyword = ref('')
const status = ref<User['status'] | 'all' | 'preauth' | 'expired' | 'banned' | 'resigned'>('all')
const roleFilter = ref<Feature | 'super_admin' | 'all'>('all')
const statusLabels = { pending: '待授权', active: '已启用', disabled: '已禁用' }
const ssoLabels = { normal: '正常', banned: '已封禁', resigned: '已离职' }
const keyLabels = { none: '未领取', enabled: '已启用', disabled: '已停用' }
const actionLabels: Record<string, string> = {
  login: '登录', logout: '退出登录', login_denied: '登录被拒绝', permissions: '分配权限',
  preauth: '预授权', preauth_revoke: '撤销预授权',
  status: '修改状态', revoke: '强制退出', user_banned: 'SSO 停用',
  mcp_issue: '领取个人 MCP Key', mcp_reset: '重置个人 MCP Key', mcp_key: '管理个人 MCP Key'
}
function isPreauthorized(user: User) {
  return user.sso_status === 'normal' && !user.last_login_at && !!user.role && user.role !== 'super_admin'
}
function displayNameOf(user: User) {
  return user.name || user.username || '未登录用户'
}
function auditDetail(log: AuditLog) {
  if (log.action === 'mcp_key') {
    if (log.detail === 'enabled') return '重新开放领取'
    if (log.detail === 'disabled') return '停用并使旧 Key 失效'
  }
  if (log.action === 'permissions' || log.action === 'preauth') {
    try {
      const grant = JSON.parse(log.detail) as User & { name?: string }
      const prefix = log.action === 'preauth' && grant.name ? `${grant.name} · ` : ''
      const expiryText = grant.role === 'super_admin' ? '永久' : (grant.expires_at ? `有效至 ${grant.expires_at}` : '永久')
      return `${prefix}${formatUserAccess(grant)} · ${gameScope(grant)} · ${formatLookbackDays(grant.max_lookback_days, grant.role)} · ${expiryText}`
    } catch { return log.detail }
  }
  if (log.action === 'preauth_revoke') return log.detail ? `已撤销（${log.detail}）` : '已撤销未登录预授权'
  if (log.action === 'user_banned') return ssoLabels[log.detail as User['sso_status']] || log.detail
  return statusLabels[log.detail as User['status']] || log.detail || '—'
}
const pendingCount = computed(() => users.value.filter(u => u.status === 'pending' && u.sso_status === 'normal').length)
const filteredUsers = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  return users.value.filter(u => (status.value === 'all'
    || (status.value === 'preauth' ? isPreauthorized(u)
      : status.value === 'expired' ? u.sso_status === 'normal' && !!u.expired
      : status.value === 'active' ? u.sso_status === 'normal' && u.status === 'active' && !u.expired
      : (u.sso_status === 'normal' ? u.status : u.sso_status) === status.value))
    && (roleFilter.value === 'all'
      || (roleFilter.value === 'super_admin' ? u.role === 'super_admin' : effectiveFeatures(u).includes(roleFilter.value)))
    && `${u.name} ${u.username} ${u.sso_user_id}`.toLowerCase().includes(q))
})
function gameScope(user: User) {
  return describeGrant(user, props)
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

const dialogMode = ref<'edit' | 'preauth' | null>(null)
const editing = ref<User | null>(null)
const preauthSsoId = ref('')
const preauthName = ref('')
const saving = ref(false)
const lookbackPresets = [7, 30, 45, 90, 180, 365]
const expiresPresets = [
  { label: '7 天', days: 7 },
  { label: '30 天', days: 30 },
  { label: '90 天', days: 90 },
  { label: '1 年', days: 365 }
]
const shanghaiToday = () => shanghaiDateString(0)
function isPastExpiryDate(date: Date): boolean {
  return isDateBeforeMin(date, shanghaiToday())
}
function expiryRemainText(user: User): string {
  if (user.role === 'super_admin' || !user.expires_at || user.expired) return ''
  const diff = daysUntilExpiry(user.expires_at, shanghaiToday())
  if (diff === null || diff > 7) return ''
  return diff === 0 ? '今日到期' : `剩 ${diff} 天`
}
function onExpiresLimitedChange(val: string | number | boolean | undefined) {
  if (val && !form.expiresAt) form.expiresAt = shanghaiDateString(29)
}
const form = reactive({
  superAdmin: false,
  query: true,
  monitor: false,
  chat: false,
  allGames: false,
  lookbackLimited: true,
  maxLookbackDays: DEFAULT_MAX_LOOKBACK_DAYS,
  expiresLimited: false,
  expiresAt: ''
})
const parsedPreauthSsoId = computed(() => {
  const raw = preauthSsoId.value.trim()
  if (!/^\d+$/.test(raw)) return 0
  const n = Number(raw)
  return Number.isSafeInteger(n) && n >= 1 ? n : 0
})
const preauthSsoIdError = computed(() => {
  if (!preauthSsoId.value.trim()) return ''
  return parsedPreauthSsoId.value ? '' : 'SSO ID 必须为正整数'
})
const existingPreauthUser = computed(() =>
  parsedPreauthSsoId.value ? users.value.find(u => u.sso_user_id === parsedPreauthSsoId.value) ?? null : null
)
const tree = computed(() => scopeTree(props))
const treeRef = ref<TreeInstance>()
const scopeSearch = ref('')
const checked = ref(new Set<string>())
const selection = computed(() => selectedScopes(tree.value, checked.value))
const grant = computed(() => {
  const isSuper = dialogMode.value === 'edit' && form.superAdmin
  if (!isSuper && !form.allGames && selection.value.missing.size) return null
  return permissionGrant({
    ...form,
    superAdmin: isSuper,
    ...selection.value,
    maxLookbackDays: isSuper ? null : (form.lookbackLimited ? form.maxLookbackDays : null),
    expiresAt: isSuper ? null : (form.expiresLimited ? form.expiresAt : null)
  })
})
const expiresDateError = computed(() => {
  if ((dialogMode.value === 'edit' && form.superAdmin) || !form.expiresLimited) return ''
  if (!form.expiresAt) return '请选择有效截止日期'
  const unchangedExpired = dialogMode.value === 'edit' && editing.value?.expires_at === form.expiresAt
  if (!unchangedExpired && form.expiresAt < shanghaiToday()) return '截止日期不能早于今天'
  return ''
})
const canSubmitDialog = computed(() => {
  if (!grant.value || expiresDateError.value) return false
  if (dialogMode.value === 'preauth') {
    return parsedPreauthSsoId.value >= 1 && !existingPreauthUser.value && grant.value.role !== 'super_admin'
  }
  return !!editing.value
})
const gameScopePreview = computed(() => grant.value ? describeGrant(grant.value, props) : '')
function inherited(node: ScopeNode) {
  return node.parents.some(k => checked.value.has(k))
}
function partiallyChecked(node: ScopeNode): boolean {
  return node.children.some(child => checked.value.has(child.key) || partiallyChecked(child))
}
function matchScope(value: string, node: ScopeNode) {
  return node.search.includes(value.trim().toLowerCase())
}
watch(scopeSearch, value => treeRef.value?.filter(value))
function closeDialog() {
  dialogMode.value = null
  editing.value = null
}
function openPreauth() {
  editing.value = null
  preauthSsoId.value = ''
  preauthName.value = ''
  form.superAdmin = false
  form.query = true
  form.monitor = false
  form.chat = false
  form.allGames = false
  form.lookbackLimited = true
  form.maxLookbackDays = DEFAULT_MAX_LOOKBACK_DAYS
  form.expiresLimited = false
  form.expiresAt = ''
  scopeSearch.value = ''
  checked.value = new Set()
  dialogMode.value = 'preauth'
}
function openEditor(user: User) {
  const feats = user.status === 'pending' ? ['query' as Feature] : effectiveFeatures(user)
  form.superAdmin = user.role === 'super_admin'
  form.query = feats.includes('query')
  form.monitor = feats.includes('monitor')
  form.chat = feats.includes('chat')
  form.allGames = user.all_games
  if (user.status === 'pending' || user.role === 'super_admin') {
    form.lookbackLimited = true
    form.maxLookbackDays = DEFAULT_MAX_LOOKBACK_DAYS
  } else if (typeof user.max_lookback_days === 'number' && user.max_lookback_days > 0) {
    form.lookbackLimited = true
    form.maxLookbackDays = user.max_lookback_days
  } else {
    form.lookbackLimited = false
    form.maxLookbackDays = DEFAULT_MAX_LOOKBACK_DAYS
  }
  if (user.role !== 'super_admin' && user.expires_at) {
    form.expiresLimited = true
    form.expiresAt = user.expires_at
  } else {
    form.expiresLimited = false
    form.expiresAt = ''
  }
  scopeSearch.value = ''
  checked.value = checkedScopes(user)
  editing.value = user
  dialogMode.value = 'edit'
}

async function apply(user: User | null, perform: () => Promise<unknown>, message: string) {
  if (saving.value || !can('users.manage')) return
  saving.value = true
  try {
    await perform()
    closeDialog()
    ElMessage.success(message)
    if (user && user.id === currentUser.value?.id) emit('session-changed')
    else await reload()
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '操作失败'))
    if (dialogMode.value === 'preauth') void reload()
  } finally {
    saving.value = false
  }
}

function savePermissions() {
  const payload = grant.value
  if (!payload) return
  if (dialogMode.value === 'preauth') {
    if (!canSubmitDialog.value) return
    void apply(
      null,
      () => userApi.preauthorize({
        ...payload,
        sso_user_id: parsedPreauthSsoId.value,
        display_name: preauthName.value.trim()
      }),
      '预授权已生效，用户首次 SSO 登录即可直接进入工作台'
    )
    return
  }
  const user = editing.value
  if (!user) return
  void apply(user, () => userApi.permissions(user.id, payload), user.status === 'pending' ? '已授权并启用账号' : '权限已更新')
}

async function confirmAction(user: User, action: 'active' | 'disabled' | 'revoke' | 'revokePreauth' | 'stopKey' | 'allowKey') {
  const label = {
    active: '启用',
    disabled: '禁用',
    revoke: '强制退出',
    revokePreauth: '撤销预授权',
    stopKey: '停用个人 MCP Key',
    allowKey: '重新开放个人 MCP Key'
  }[action]
  const effect = {
    active: '账号将按已分配的权限和数据范围访问工作台。已停用的个人 Key 需另行开放。',
    disabled: '该账号将无法访问工作台，个人 MCP Key 将永久失效。',
    revoke: '该账号的现有会话将失效，再次访问时需重新登录。',
    revokePreauth: '该账号尚未登录过系统，撤销后将删除此预授权记录，后续仍可重新预授权。',
    stopKey: '旧 Key 将永久失效，用户不能自行重置或重新领取。',
    allowKey: '用户下次打开「我的 MCP」时将领取新 Key，旧 Key 不会恢复。'
  }[action]
  try {
    await ElMessageBox.confirm(`确认${label}「${displayNameOf(user)}」（SSO ID ${user.sso_user_id}）？${effect}`, label, {
      type: 'warning', confirmButtonText: label, cancelButtonText: '取消'
    })
  } catch {
    return
  }
  await apply(user, () => {
    if (action === 'stopKey' || action === 'allowKey') return userApi.setMcpKeyEnabled(user.id, action === 'allowKey')
    if (action === 'revokePreauth') return userApi.revokePreauth(user.id)
    return action === 'revoke' ? userApi.revoke(user.id) : userApi.status(user.id, action)
  }, `已${label}`)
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
          <el-select v-model="roleFilter" size="small" aria-label="权限" style="width: 120px;">
            <el-option value="all" label="全部权限" />
            <el-option v-for="feat in ALL_FEATURES" :key="feat" :value="feat" :label="featureLabels[feat]" />
            <el-option value="super_admin" label="超级管理员" />
          </el-select>
          <el-select v-model="status" size="small" aria-label="账号状态" style="width: 132px;">
            <el-option value="all" label="全部状态" />
            <el-option v-for="(label, code) in statusLabels" :key="code" :value="code" :label="label" />
            <el-option value="preauth" label="已预授权(未登录)" />
            <el-option value="expired" label="已过期" />
            <el-option value="banned" label="已封禁" />
            <el-option value="resigned" label="已离职" />
          </el-select>
          <el-input v-model="keyword" clearable size="small" placeholder="搜索姓名 / 用户名 / SSO ID" style="width: 220px;" />
          <el-button type="primary" size="small" :disabled="loading || saving" @click="openPreauth">预授权用户</el-button>
        </div>
      </div>
      <div class="aw-panel-body aw-table-fill">
        <el-table v-loading="loading" :data="filteredUsers" height="100%" size="small" stripe>
          <el-table-column label="用户 / SSO ID" min-width="180">
            <template #default="{ row }: { row: User }">
              <strong>{{ displayNameOf(row) }}</strong>
              <span v-if="row.id === currentUser?.id" class="self">（本人）</span>
              <div class="aw-panel-sub aw-num">{{ row.username ? `${row.username} · ` : '' }}SSO ID {{ row.sso_user_id }}</div>
            </template>
          </el-table-column>
          <el-table-column label="账号状态" width="104">
            <template #default="{ row }: { row: User }">
              <span v-if="row.sso_status !== 'normal'" class="blocked">SSO {{ ssoLabels[row.sso_status] }}</span>
              <span v-else class="aw-status-pill" :class="{ 'is-ok': row.status === 'active', 'is-muted': row.status === 'disabled', pending: row.status === 'pending' }">{{ statusLabels[row.status] }}</span>
            </template>
          </el-table-column>
          <el-table-column label="权限" width="132">
            <template #default="{ row }: { row: User }">{{ formatUserAccess(row) }}</template>
          </el-table-column>
          <el-table-column label="数据范围" min-width="160" show-overflow-tooltip>
            <template #default="{ row }">{{ gameScope(row) }}</template>
          </el-table-column>
          <el-table-column label="数据期限" width="104">
            <template #default="{ row }: { row: User }">{{ row.role ? formatLookbackDays(row.max_lookback_days, row.role) : '默认 45 天' }}</template>
          </el-table-column>
          <el-table-column label="有效期" width="146">
            <template #default="{ row }: { row: User }">
              <div v-if="row.role !== 'super_admin' && row.expires_at" class="expiry-cell">
                <span class="aw-num" :class="{ blocked: row.expired }">{{ row.expires_at }}</span>
                <span v-if="row.expired" class="aw-status-pill is-danger">已过期</span>
                <span v-else-if="expiryRemainText(row)" class="aw-status-pill pending">{{ expiryRemainText(row) }}</span>
              </div>
              <span v-else>{{ formatExpiresAt(row.expires_at, row.role) }}</span>
            </template>
          </el-table-column>
          <el-table-column v-if="can('mcp.manage')" label="个人 MCP Key" width="146">
            <template #default="{ row }: { row: User }">
              <div class="aw-actions">
                <span>{{ keyLabels[row.mcp_key_status] || '—' }}</span>
                <el-button v-if="row.mcp_key_status === 'enabled'" link type="danger" size="small" :disabled="saving || loading || row.sso_status !== 'normal' || row.status !== 'active'" @click="confirmAction(row, 'stopKey')">停用</el-button>
                <el-button v-else-if="row.mcp_key_status === 'disabled'" link type="primary" size="small" :disabled="saving || loading || row.sso_status !== 'normal' || row.status !== 'active'" @click="confirmAction(row, 'allowKey')">重新开放</el-button>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="最近登录" width="178">
            <template #default="{ row }: { row: User }">
              <span v-if="isPreauthorized(row)" class="preauth-note">未登录（已预授权）</span>
              <span v-else class="aw-num">{{ formatTime(row.last_login_at) }}</span>
            </template>
          </el-table-column>
          <el-table-column label="操作" width="222" fixed="right">
            <template #default="{ row }: { row: User }">
              <div class="aw-actions">
                <el-button link type="primary" size="small" :disabled="saving || loading || row.sso_status !== 'normal'" @click="openEditor(row)">{{ row.status === 'pending' ? '授权' : '修改权限' }}</el-button>
                <el-button v-if="row.status === 'disabled'" link type="primary" size="small" :disabled="saving || loading || !row.role || row.sso_status !== 'normal'" @click="confirmAction(row, 'active')">启用</el-button>
                <el-button v-else link type="danger" size="small" :disabled="saving || loading || row.sso_status !== 'normal'" @click="confirmAction(row, 'disabled')">禁用</el-button>
                <el-button v-if="isPreauthorized(row)" link type="danger" size="small" :disabled="saving || loading" @click="confirmAction(row, 'revokePreauth')">撤销预授权</el-button>
                <el-button v-else link size="small" :disabled="saving || loading" @click="confirmAction(row, 'revoke')">强制退出</el-button>
              </div>
            </template>
          </el-table-column>
          <template #empty>{{ users.length ? '没有匹配的账号，请调整搜索词或状态' : '用户首次通过 SSO 登录后会出现在这里，或点击右上角「预授权用户」提前分配权限' }}</template>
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

    <el-dialog :model-value="!!dialogMode" :title="dialogMode === 'preauth' ? '预授权用户' : editing?.status === 'pending' ? '授权并启用账号' : '修改权限'" width="min(610px, 94vw)" style="margin-top: 5vh; margin-bottom: 5vh;"
      :close-on-click-modal="false" :close-on-press-escape="!saving" :show-close="!saving" @close="closeDialog">
      <el-form v-if="dialogMode" size="small" label-width="82px" :disabled="saving">
        <template v-if="dialogMode === 'preauth'">
          <el-form-item label="SSO ID" required>
            <div class="preauth-field">
              <el-input v-model="preauthSsoId" clearable placeholder="请输入数字 SSO ID，例如 260" />
              <div v-if="preauthSsoIdError" class="blocked">{{ preauthSsoIdError }}</div>
              <div v-else-if="existingPreauthUser" class="preauth-conflict">
                <span class="blocked">
                  {{ existingPreauthUser.sso_status !== 'normal'
                    ? `该 SSO ID 已被 SSO ${ssoLabels[existingPreauthUser.sso_status]}，无法预授权。`
                    : `该 SSO ID 已存在（${displayNameOf(existingPreauthUser)}，${statusLabels[existingPreauthUser.status]}），请直接修改权限。` }}
                </span>
                <el-button v-if="existingPreauthUser.sso_status === 'normal'" link type="primary" size="small" @click="openEditor(existingPreauthUser)">
                  去修改该账号权限
                </el-button>
              </div>
              <div v-else class="aw-panel-sub">请核对工单中的 SSO ID；用户首次通过 SSO 登录时将自动生效。</div>
            </div>
          </el-form-item>
          <el-form-item label="备注姓名">
            <div class="preauth-field">
              <el-input v-model="preauthName" clearable maxlength="191" placeholder="选填，例如 玩心-王东成" />
              <div class="aw-panel-sub">仅用于未登录前在列表中识别，用户首次 SSO 登录后会自动同步为 SSO 真实姓名。</div>
            </div>
          </el-form-item>
        </template>
        <el-form-item v-else-if="editing" label="账号">
          <strong>{{ displayNameOf(editing) }}（SSO ID {{ editing.sso_user_id }}）</strong>
        </el-form-item>
        <el-form-item label="业务权限" required>
          <div>
            <el-checkbox v-if="dialogMode === 'edit' && form.superAdmin" :model-value="true" disabled>查询</el-checkbox>
            <el-checkbox v-else v-model="form.query">查询</el-checkbox>
            <div class="aw-panel-sub">参考看板、汇总导出、语义 SQL 和个人 MCP Key。</div>
            <el-checkbox v-if="dialogMode === 'edit' && form.superAdmin" :model-value="true" disabled>监控</el-checkbox>
            <el-checkbox v-else v-model="form.monitor">监控</el-checkbox>
            <div class="aw-panel-sub">监控中心（查看、创建、编辑和运行规则，含自定义 SQL 规则），以及明细底表与分析包导出。</div>
            <el-checkbox v-if="dialogMode === 'edit' && form.superAdmin" :model-value="true" disabled>聊天</el-checkbox>
            <el-checkbox v-else v-model="form.chat">聊天</el-checkbox>
            <div class="aw-panel-sub">聊天监控（检索、实时盯屏、查看上下文与导出 CSV）。</div>
            <div v-if="!(dialogMode === 'edit' && form.superAdmin) && !form.query && !form.monitor && !form.chat" class="blocked">请至少选择一项业务权限</div>
            <div v-if="dialogMode === 'preauth'" class="aw-panel-sub">预授权仅支持业务权限；如需授予超级管理员，请在用户首次登录后调整。</div>
          </div>
        </el-form-item>
        <el-form-item v-if="dialogMode === 'edit'" label="管理权限">
          <el-checkbox v-model="form.superAdmin">超级管理员</el-checkbox>
          <div class="aw-panel-sub">包含查询、监控和聊天，可管理用户、MCP 和通知渠道。</div>
        </el-form-item>
        <el-form-item v-if="dialogMode === 'edit' && form.superAdmin" label="数据范围">超级管理员可访问全部游戏（含未来新增）</el-form-item>
        <el-form-item v-else label="数据范围" required>
          <el-radio-group v-model="form.allGames" size="small">
            <el-radio-button :value="false">按范围授权</el-radio-button>
            <el-radio-button :value="true">全部游戏</el-radio-button>
          </el-radio-group>
          <div v-if="form.allGames" class="aw-panel-sub">包括未来新增的游戏、大区和区服组。</div>
          <div v-else class="scope-picker">
            <div class="aw-panel-sub">选中游戏或大区会包含未来新增的下级。逐项勾选只授权所选项。</div>
            <el-input v-model="scopeSearch" size="small" clearable placeholder="搜索游戏、大区、区服组名称 / 编码 / ID" />
            <el-tree ref="treeRef" :data="tree" node-key="key" class="scope-tree" default-expand-all
              :expand-on-click-node="false" :filter-node-method="matchScope">
              <template #default="{ data }">
                <el-checkbox :indeterminate="partiallyChecked(data)" :disabled="inherited(data)" :model-value="checked.has(data.key) || inherited(data)"
                  @click.stop @change="toggleScope(checked, data)">
                  {{ data.label }}
                  <span v-if="inherited(data)" class="aw-panel-sub">上级已包含</span>
                  <span v-else-if="data.parents.length < 2" class="aw-panel-sub">{{ data.parents.length ? '整区' : '整款游戏' }} · 含未来新增</span>
                </el-checkbox>
              </template>
              <template #empty>{{ scopeSearch ? '未找到匹配的范围' : '暂无游戏，请刷新重试' }}</template>
            </el-tree>
            <div v-if="selection.missing.size" class="blocked">有 {{ selection.missing.size }} 项旧授权未匹配，请刷新或清空后重新选择。</div>
            <div class="scope-summary">
              <span class="aw-panel-sub">{{ grant ? gameScopePreview : '请至少选择一个授权范围' }}</span>
              <el-button size="small" link type="primary" :disabled="!checked.size" @click="checked.clear()">清空</el-button>
            </div>
          </div>
        </el-form-item>
        <el-form-item v-if="dialogMode === 'edit' && form.superAdmin" label="数据期限">超级管理员不限可查天数</el-form-item>
        <el-form-item v-else label="数据期限" required>
          <div class="lookback-picker">
            <el-radio-group v-model="form.lookbackLimited" size="small">
              <el-radio-button :value="true">限制最近天数</el-radio-button>
              <el-radio-button :value="false">不限</el-radio-button>
            </el-radio-group>
            <template v-if="form.lookbackLimited">
              <div class="lookback-row">
                <el-input-number v-model="form.maxLookbackDays" :min="1" :max="MAX_ALLOWED_LOOKBACK_DAYS" :step="1" :precision="0" controls-position="right" style="width: 118px;" />
                <span class="aw-panel-sub" style="margin: 0;">天（含今日，Asia/Shanghai）</span>
              </div>
              <div class="lookback-presets">
                <el-button v-for="d in lookbackPresets" :key="d" size="small" :type="form.maxLookbackDays === d ? 'primary' : 'default'" plain @click="form.maxLookbackDays = d">
                  {{ d }} 天{{ d === DEFAULT_MAX_LOOKBACK_DAYS ? '（默认）' : '' }}
                </el-button>
              </div>
              <div class="aw-panel-sub">同时约束参考看板、报表导出、语义 SQL、个人 MCP Key 与自定义 SQL 监控。</div>
            </template>
            <div v-else class="aw-panel-sub">该账号可查询授权范围内的全部历史数据。</div>
          </div>
        </el-form-item>
        <el-form-item v-if="dialogMode === 'edit' && form.superAdmin" label="账号有效期">超级管理员永久有效</el-form-item>
        <el-form-item v-else label="账号有效期" required>
          <div class="lookback-picker">
            <el-radio-group v-model="form.expiresLimited" size="small" @change="onExpiresLimitedChange">
              <el-radio-button :value="false">永久有效</el-radio-button>
              <el-radio-button :value="true">指定截止日期</el-radio-button>
            </el-radio-group>
            <template v-if="form.expiresLimited">
              <div class="lookback-row">
                <el-date-picker v-model="form.expiresAt" type="date" value-format="YYYY-MM-DD" format="YYYY-MM-DD"
                  placeholder="选择截止日期" :disabled-date="isPastExpiryDate" :clearable="false" style="width: 158px;" />
                <span class="aw-panel-sub" style="margin: 0;">含当天（Asia/Shanghai）</span>
              </div>
              <div class="lookback-presets">
                <el-button v-for="preset in expiresPresets" :key="preset.days" size="small"
                  :type="form.expiresAt === shanghaiDateString(preset.days - 1) ? 'primary' : 'default'" plain
                  @click="form.expiresAt = shanghaiDateString(preset.days - 1)">
                  {{ preset.label }}
                </el-button>
              </div>
              <div v-if="expiresDateError" class="blocked">{{ expiresDateError }}</div>
              <div v-else-if="dialogMode === 'edit' && editing?.expired && editing.expires_at === form.expiresAt" class="blocked">
                当前已过期（{{ editing.expires_at }}），延长日期或改为永久有效后自动恢复。
              </div>
              <div class="aw-panel-sub">到期后自动拦截登录、现有会话、个人 MCP Key 与告警通知；延长日期后立即恢复，无需重新启用或重开 Key。</div>
            </template>
            <div v-else class="aw-panel-sub">不设截止日期，除非手动禁用或 SSO 停用。</div>
          </div>
        </el-form-item>
        <el-alert v-if="dialogMode === 'edit' && editing?.role === 'super_admin' && !form.superAdmin" type="warning" :closable="false" title="降级后个人 MCP Key 将按新权限生效。" />
      </el-form>
      <template #footer>
        <el-button :disabled="saving" @click="closeDialog">取消</el-button>
        <el-button type="primary" :loading="saving" :disabled="!canSubmitDialog" @click="savePermissions">
          {{ dialogMode === 'preauth' ? '确认预授权' : editing?.status === 'pending' ? '授权并启用' : '保存权限' }}
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.system-page .aw-panel-head { flex-wrap: wrap; }
.pending { color: #92400e; background: var(--aw-warn-soft); }
.self { color: var(--aw-accent); }
.blocked { color: var(--aw-danger); }
.preauth-note { color: var(--aw-accent); font-size: 12px; }
.preauth-field { display: grid; gap: 4px; width: 100%; line-height: 1.5; }
.preauth-conflict { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.scope-picker { display: grid; gap: 8px; width: 100%; min-width: 0; margin-top: 6px; line-height: 1.5; }
.scope-tree { max-height: min(32vh, 290px); overflow: auto; border: 1px solid var(--aw-line); border-radius: var(--aw-radius); }
.scope-tree :deep(.el-tree-node__content) { width: max-content; min-width: 100%; height: 28px; }
.scope-tree .aw-panel-sub { margin-left: 6px; }
.scope-summary { display: flex; align-items: start; justify-content: space-between; gap: 12px; max-height: 70px; overflow: auto; }
.lookback-picker { display: grid; gap: 8px; width: 100%; line-height: 1.5; }
.lookback-row { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.lookback-presets { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
.lookback-presets .el-button + .el-button { margin-left: 0; }
.expiry-cell { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
@media (max-width: 820px) {
  .system-page .aw-panel-fill { flex: none; height: 70vh; }
}
</style>
