<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox, type TreeInstance } from 'element-plus'
import { userApi, type AuditLog } from '../api/authClient'
import { extractErrorMessage } from '../api/client'
import {
  can, currentUser, DEFAULT_MAX_LOOKBACK_DAYS, formatLookbackDays, MAX_ALLOWED_LOOKBACK_DAYS,
  permissionGrant, roleLabels, type Role, type User
} from '../auth/authStore'
import { checkedScopes, describeGrant, scopeTree, selectedScopes, toggleScope, type ScopeNode } from '../auth/dataScopes'
import type { ScopeOptions } from '../types/analytics'

const props = defineProps<ScopeOptions>()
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
const keyLabels = { none: '未领取', enabled: '已启用', disabled: '已停用' }
const actionLabels: Record<string, string> = {
  login: '登录', logout: '退出登录', login_denied: '登录被拒绝', permissions: '分配权限',
  status: '修改状态', revoke: '强制退出', user_banned: 'SSO 停用',
  mcp_issue: '领取个人 MCP Key', mcp_reset: '重置个人 MCP Key', mcp_key: '管理个人 MCP Key'
}
function auditDetail(log: AuditLog) {
  if (log.action === 'mcp_key') {
    if (log.detail === 'enabled') return '重新开放领取'
    if (log.detail === 'disabled') return '停用并使旧 Key 失效'
  }
  if (log.action === 'permissions') {
    try {
      const grant = JSON.parse(log.detail) as User
      return `${grant.role && roleLabels[grant.role]} · ${gameScope(grant)} · ${formatLookbackDays(grant.max_lookback_days, grant.role)}`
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

const editing = ref<User | null>(null)
const saving = ref(false)
const lookbackPresets = [7, 30, 45, 90, 180, 365]
const form = reactive({
  superAdmin: false,
  monitor: false,
  allGames: false,
  lookbackLimited: true,
  maxLookbackDays: DEFAULT_MAX_LOOKBACK_DAYS
})
const tree = computed(() => scopeTree(props))
const treeRef = ref<TreeInstance>()
const scopeSearch = ref('')
const checked = ref(new Set<string>())
const selection = computed(() => selectedScopes(tree.value, checked.value))
const grant = computed(() => {
  if (!form.superAdmin && !form.allGames && selection.value.missing.size) return null
  return permissionGrant({
    ...form,
    ...selection.value,
    maxLookbackDays: form.superAdmin ? null : (form.lookbackLimited ? form.maxLookbackDays : null)
  })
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
function openEditor(user: User) {
  form.superAdmin = user.role === 'super_admin'
  form.monitor = user.role === 'operator'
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
  scopeSearch.value = ''
  checked.value = checkedScopes(user)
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
  const payload = grant.value
  if (!user || !payload) return
  void apply(user, () => userApi.permissions(user.id, payload), user.status === 'pending' ? '已授权并启用账号' : '权限已更新')
}

async function confirmAction(user: User, action: 'active' | 'disabled' | 'revoke' | 'stopKey' | 'allowKey') {
  const label = { active: '启用', disabled: '禁用', revoke: '强制退出', stopKey: '停用个人 MCP Key', allowKey: '重新开放个人 MCP Key' }[action]
  const effect = {
    active: '账号将按已分配的权限和数据范围访问工作台。已停用的个人 Key 需另行开放。',
    disabled: '该账号将无法访问工作台，个人 MCP Key 将永久失效，已创建的历史 Key 也会停用。',
    revoke: '该账号的现有会话将失效，再次访问时需重新登录。',
    stopKey: '旧 Key 将永久失效，用户不能自行重置或重新领取。',
    allowKey: '用户下次打开「我的 MCP」时将领取新 Key，旧 Key 不会恢复。'
  }[action]
  try {
    await ElMessageBox.confirm(`确认${label}「${user.name || user.username}」（SSO ID ${user.sso_user_id}）？${effect}`, label, {
      type: 'warning', confirmButtonText: label, cancelButtonText: '取消'
    })
  } catch {
    return
  }
  await apply(user, () => {
    if (action === 'stopKey' || action === 'allowKey') return userApi.setMcpKeyEnabled(user.id, action === 'allowKey')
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
          <el-table-column label="权限" width="104">
            <template #default="{ row }: { row: User }">{{ row.role ? roleLabels[row.role] : '未分配' }}</template>
          </el-table-column>
          <el-table-column label="数据范围" min-width="160" show-overflow-tooltip>
            <template #default="{ row }">{{ gameScope(row) }}</template>
          </el-table-column>
          <el-table-column label="数据期限" width="104">
            <template #default="{ row }: { row: User }">{{ row.role ? formatLookbackDays(row.max_lookback_days, row.role) : '默认 45 天' }}</template>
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

    <el-dialog :model-value="!!editing" :title="editing?.status === 'pending' ? '授权并启用账号' : '修改权限'" width="min(610px, 94vw)" style="margin-top: 5vh; margin-bottom: 5vh;"
      :close-on-click-modal="false" :close-on-press-escape="!saving" :show-close="!saving" @close="editing = null">
      <el-form v-if="editing" size="small" label-width="82px" :disabled="saving">
        <el-form-item label="账号">
          <strong>{{ editing.name || editing.username }}（SSO ID {{ editing.sso_user_id }}）</strong>
        </el-form-item>
        <el-form-item label="业务权限">
          <div>
            <el-checkbox :model-value="true" disabled>查询（必选）</el-checkbox>
            <div class="aw-panel-sub">看板、AI、汇总导出、语义 SQL、个人 MCP 和监控记录。</div>
            <el-checkbox v-if="form.superAdmin" :model-value="true" disabled>监控</el-checkbox>
            <el-checkbox v-else v-model="form.monitor">监控</el-checkbox>
            <div class="aw-panel-sub">可创建、编辑和运行监控规则，包括自定义 SQL 规则。</div>
          </div>
        </el-form-item>
        <el-form-item label="管理权限">
          <el-checkbox v-model="form.superAdmin">超级管理员</el-checkbox>
          <div class="aw-panel-sub">包含查询和监控，可管理用户、MCP 和通知渠道，导出明细底表。</div>
        </el-form-item>
        <el-form-item v-if="form.superAdmin" label="数据范围">超级管理员可访问全部游戏（含未来新增）</el-form-item>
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
        <el-form-item v-if="form.superAdmin" label="数据期限">超级管理员不限可查天数</el-form-item>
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
        <el-alert v-if="editing.role === 'super_admin' && !form.superAdmin" type="warning" :closable="false" title="降级将停用该账号创建的历史 Key，个人 MCP Key 按新权限生效。" />
      </el-form>
      <template #footer>
        <el-button :disabled="saving" @click="editing = null">取消</el-button>
        <el-button type="primary" :loading="saving" :disabled="!grant" @click="savePermissions">{{ editing?.status === 'pending' ? '授权并启用' : '保存权限' }}</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.system-page .aw-panel-head { flex-wrap: wrap; }
.pending { color: #92400e; background: var(--aw-warn-soft); }
.self { color: var(--aw-accent); }
.blocked { color: var(--aw-danger); }
.scope-picker { display: grid; gap: 8px; width: 100%; min-width: 0; margin-top: 6px; line-height: 1.5; }
.scope-tree { max-height: min(32vh, 290px); overflow: auto; border: 1px solid var(--aw-line); border-radius: var(--aw-radius); }
.scope-tree :deep(.el-tree-node__content) { width: max-content; min-width: 100%; height: 28px; }
.scope-tree .aw-panel-sub { margin-left: 6px; }
.scope-summary { display: flex; align-items: start; justify-content: space-between; gap: 12px; max-height: 70px; overflow: auto; }
.lookback-picker { display: grid; gap: 8px; width: 100%; line-height: 1.5; }
.lookback-row { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.lookback-presets { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
.lookback-presets .el-button + .el-button { margin-left: 0; }
@media (max-width: 820px) {
  .system-page .aw-panel-fill { flex: none; height: 70vh; }
}
</style>
