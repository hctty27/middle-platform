<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { authMode, type User } from '../../auth/authStore'
import { extractErrorMessage } from '../../api/client'
import { mcpMonitorApi } from '../../api/mcpMonitorClient'
import type { NotifyChannel } from '../../types/mcpMonitor'

const props = defineProps<{
  channels: NotifyChannel[]
  loading: boolean
  users?: User[]
  feishuAppConfigured?: boolean
}>()

const emit = defineEmits<{
  (e: 'changed'): void
}>()

const isSSO = computed(() => authMode() === 'sso')
const hasFeishuAppChannel = computed(() => props.channels.some(c => c.channel_type === 'feishu_app'))
const userMap = computed(() => {
  const m: Record<number, User> = {}
  for (const u of props.users || []) m[u.sso_user_id] = u
  return m
})

const dialogVisible = ref(false)
const editingChannelId = ref<number | null>(null)
const savingChannel = ref(false)
const testingChannelId = ref<number | null>(null)
const channelForm = reactive({
  code: '',
  name: '',
  channel_type: 'feishu_app' as 'feishu_app' | 'feishu_webhook',
  webhook_url: '',
  signing_secret: '',
  sso_user_ids: [] as number[],
  enabled: true,
  description: ''
})

function userOptionLabel(u: User): string {
  const name = u.name || u.username || `SSO #${u.sso_user_id}`
  const extra = [u.username, `SSO #${u.sso_user_id}`].filter(Boolean).join(' · ')
  return `${name} (${extra})`
}

function userStatusTag(u: User): string {
  if (u.sso_status === 'resigned') return '已离职'
  if (u.sso_status === 'banned') return '已封禁'
  if (u.status === 'disabled') return '已禁用'
  if (u.status === 'pending') return '待授权'
  return ''
}

function formatAppTargets(ids?: number[]): string {
  if (!ids?.length) return '未设置接收人'
  const names = ids.map(id => userMap.value[id]?.name || `SSO #${id}`)
  if (names.length <= 3) return `${names.join('、')}（${names.length} 人）`
  return `${names.slice(0, 3).join('、')} 等 ${names.length} 人`
}

function openCreate() {
  editingChannelId.value = null
  channelForm.code = ''
  channelForm.name = ''
  channelForm.channel_type = isSSO.value ? 'feishu_app' : 'feishu_webhook'
  channelForm.webhook_url = ''
  channelForm.signing_secret = ''
  channelForm.sso_user_ids = []
  channelForm.enabled = true
  channelForm.description = ''
  dialogVisible.value = true
}

function openEdit(c: NotifyChannel) {
  editingChannelId.value = c.id
  channelForm.code = c.code ?? ''
  channelForm.name = c.name
  channelForm.channel_type = c.channel_type === 'feishu_app' ? 'feishu_app' : 'feishu_webhook'
  channelForm.webhook_url = ''
  channelForm.signing_secret = ''
  channelForm.sso_user_ids = [...(c.sso_user_ids || [])]
  channelForm.enabled = c.enabled
  channelForm.description = c.description ?? ''
  dialogVisible.value = true
}

async function saveChannel() {
  if (!channelForm.code.trim() || !channelForm.name.trim()) {
    ElMessage.warning('请填写渠道别名 code 与显示名称')
    return
  }
  if (channelForm.channel_type === 'feishu_app') {
    if (!channelForm.sso_user_ids.length) {
      ElMessage.warning('请至少选择 1 位接收人')
      return
    }
  } else if (!editingChannelId.value && !channelForm.webhook_url.trim()) {
    ElMessage.warning('请填写飞书自定义机器人 Webhook URL')
    return
  }
  savingChannel.value = true
  try {
    if (editingChannelId.value) {
      await mcpMonitorApi.updateChannel(editingChannelId.value, {
        code: channelForm.code.trim(),
        name: channelForm.name.trim(),
        webhook_url: channelForm.channel_type === 'feishu_webhook' ? (channelForm.webhook_url.trim() || undefined) : undefined,
        signing_secret: channelForm.channel_type === 'feishu_webhook' && channelForm.signing_secret.trim() ? channelForm.signing_secret.trim() : undefined,
        sso_user_ids: channelForm.channel_type === 'feishu_app' ? channelForm.sso_user_ids : undefined,
        enabled: channelForm.enabled,
        description: channelForm.description.trim()
      })
      ElMessage.success('通知渠道已更新')
    } else {
      await mcpMonitorApi.createChannel({
        code: channelForm.code.trim(),
        name: channelForm.name.trim(),
        channel_type: channelForm.channel_type,
        webhook_url: channelForm.channel_type === 'feishu_webhook' ? channelForm.webhook_url.trim() : undefined,
        signing_secret: channelForm.channel_type === 'feishu_webhook' ? channelForm.signing_secret.trim() : undefined,
        sso_user_ids: channelForm.channel_type === 'feishu_app' ? channelForm.sso_user_ids : undefined,
        enabled: channelForm.enabled,
        description: channelForm.description.trim()
      })
      ElMessage.success('通知渠道已创建')
    }
    dialogVisible.value = false
    emit('changed')
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '保存通知渠道失败'))
  } finally {
    savingChannel.value = false
  }
}

async function testChannel(c: NotifyChannel) {
  testingChannelId.value = c.id
  try {
    await mcpMonitorApi.testChannel(c.id)
    ElMessage.success(c.channel_type === 'feishu_app' ? `已向「${c.name}」发送飞书私聊测试卡片` : `已向「${c.name}」发送飞书测试卡片`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '测试推送失败'))
  } finally {
    testingChannelId.value = null
  }
}

async function removeChannel(c: NotifyChannel) {
  try {
    await ElMessageBox.confirm(`确认删除通知渠道「${c.name}」？`, '删除确认', { type: 'warning' })
    await mcpMonitorApi.deleteChannel(c.id)
    ElMessage.success('已删除')
    emit('changed')
  } catch (err) {
    if (err !== 'cancel') ElMessage.error(extractErrorMessage(err, '删除渠道失败'))
  }
}

defineExpose({ openCreate })
</script>

<template>
  <section class="aw-panel aw-panel--compact aw-panel-fill">
    <div class="aw-panel-head">
      <div>
        <div class="aw-panel-title">通知渠道管理</div>
        <div class="aw-panel-sub">支持飞书企业自建应用私聊（按 SSO 手机号解析，自动联动离职与数据权限）和飞书群 Webhook；AI 仅能看到渠道别名 <span class="aw-mono">code</span> 与名称。</div>
      </div>
    </div>
    <el-alert
      v-if="hasFeishuAppChannel && !feishuAppConfigured"
      type="warning"
      show-icon
      :closable="false"
      style="margin-bottom: 12px; flex-shrink: 0;"
      title="当前服务未配置飞书企业自建应用凭据（monitor.feishuApp.appId / appSecret 或对应环境变量），飞书应用私聊渠道暂时无法发送。"
    />
    <div class="aw-panel-body aw-table-fill">
      <el-table :data="channels" v-loading="loading" size="small" stripe height="100%" style="width: 100%;">
        <el-table-column prop="id" label="ID" width="60" />
        <el-table-column prop="code" label="AI 别名 (code)" min-width="150">
          <template #default="{ row }"><span class="aw-mono">{{ row.code }}</span></template>
        </el-table-column>
        <el-table-column prop="name" label="渠道名称" min-width="150" />
        <el-table-column label="渠道类型" width="125">
          <template #default="{ row }">
            <el-tag size="small" :type="row.channel_type === 'feishu_app' ? 'primary' : 'info'">
              {{ row.channel_type === 'feishu_app' ? '飞书应用私聊' : '飞书群 Webhook' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="推送目标" min-width="250">
          <template #default="{ row }">
            <span v-if="row.channel_type === 'feishu_app'" style="font-size: 12px;">
              {{ formatAppTargets(row.sso_user_ids) }}
            </span>
            <span v-else class="aw-mono" style="font-size: 12px;">
              {{ row.webhook_url }}
              <el-tag size="small" :type="row.has_secret ? 'success' : 'warning'" style="margin-left: 6px;">{{ row.has_secret ? '已加签' : '未加签' }}</el-tag>
            </span>
          </template>
        </el-table-column>
        <el-table-column label="启用" width="76">
          <template #default="{ row }"><el-tag size="small" :type="row.enabled ? 'success' : 'info'">{{ row.enabled ? '启用' : '停用' }}</el-tag></template>
        </el-table-column>
        <el-table-column prop="description" label="用途备注" min-width="150" />
        <el-table-column label="操作" width="180" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" size="small" :loading="testingChannelId === row.id" @click="testChannel(row)">发送测试卡片</el-button>
            <el-button link type="primary" size="small" @click="openEdit(row)">编辑</el-button>
            <el-button link type="danger" size="small" @click="removeChannel(row)">删除</el-button>
          </template>
        </el-table-column>
        <template #empty>
          <div class="aw-empty">
            <div class="aw-empty-title">尚未配置通知渠道</div>
            <div class="aw-empty-desc">支持配置飞书企业自建应用私聊接收组（按 SSO 用户推送）或飞书群自定义机器人，用于接收监控告警与运营简报。</div>
            <el-button type="primary" size="small" @click="openCreate">新增通知渠道</el-button>
          </div>
        </template>
      </el-table>
    </div>
  </section>

  <el-dialog v-model="dialogVisible" :title="editingChannelId ? '编辑通知渠道' : '新增通知渠道'" width="560px">
    <el-alert
      v-if="channelForm.channel_type === 'feishu_app' && !feishuAppConfigured"
      type="warning"
      show-icon
      :closable="false"
      style="margin-bottom: 14px;"
      title="服务端尚未配置飞书应用凭据（ANALYTICS_FEISHU_APP_ID / ANALYTICS_FEISHU_APP_SECRET），可先保存渠道，配置后生效。"
    />
    <el-alert
      v-else-if="channelForm.channel_type === 'feishu_app'"
      type="info"
      show-icon
      :closable="false"
      style="margin-bottom: 14px;"
      title="系统将根据接收人的 SSO 手机号自动匹配飞书账号并私聊推送交互式卡片；推送前自动校验在职状态与规则数据权限。"
    />
    <el-alert
      v-else
      type="info"
      show-icon
      :closable="false"
      style="margin-bottom: 14px;"
      title="在飞书群 → 设置 → 群机器人 → 添加自定义机器人 → 开启签名校验，复制 Webhook 与密钥填入下方"
    />
    <el-form label-width="115px" size="small">
      <el-form-item label="渠道类型" required>
        <el-radio-group v-model="channelForm.channel_type" :disabled="editingChannelId !== null">
          <el-radio-button value="feishu_app" :disabled="!isSSO">飞书应用私聊</el-radio-button>
          <el-radio-button value="feishu_webhook">飞书群 Webhook</el-radio-button>
        </el-radio-group>
      </el-form-item>
      <el-form-item label="AI 别名 code" required>
        <el-input v-model="channelForm.code" placeholder="例如：feishu_ops_dm（英文字母与下划线）" />
      </el-form-item>
      <el-form-item label="显示名称" required>
        <el-input v-model="channelForm.name" placeholder="例如：核心运营告警组" />
      </el-form-item>
      <template v-if="channelForm.channel_type === 'feishu_app'">
        <el-form-item label="接收人" required>
          <el-select
            v-model="channelForm.sso_user_ids"
            multiple
            filterable
            collapse-tags
            collapse-tags-tooltip
            placeholder="选择 SSO 用户（按姓名/手机号/SSO ID 搜索）"
            style="width: 100%;"
          >
            <el-option
              v-for="u in users || []"
              :key="u.sso_user_id"
              :value="u.sso_user_id"
              :label="userOptionLabel(u)"
            >
              <div style="display: flex; justify-content: space-between; align-items: center; gap: 8px;">
                <span>{{ userOptionLabel(u) }}</span>
                <el-tag v-if="userStatusTag(u)" size="small" type="warning">{{ userStatusTag(u) }}</el-tag>
              </div>
            </el-option>
          </el-select>
        </el-form-item>
      </template>
      <template v-else>
        <el-form-item label="Webhook URL" :required="!editingChannelId">
          <el-input v-model="channelForm.webhook_url" :placeholder="editingChannelId ? '留空表示不修改现有 Webhook' : 'https://open.feishu.cn/open-apis/bot/v2/hook/...'" />
        </el-form-item>
        <el-form-item label="加签 Secret">
          <el-input v-model="channelForm.signing_secret" show-password :placeholder="editingChannelId ? '留空表示不修改现有 Secret' : '飞书机器人安全设置 -> 签名校验密钥'" />
        </el-form-item>
      </template>
      <el-form-item label="用途备注">
        <el-input v-model="channelForm.description" placeholder="例如：接收正式服异常告警与日报" />
      </el-form-item>
      <el-form-item label="启用">
        <el-switch v-model="channelForm.enabled" />
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button @click="dialogVisible = false">取消</el-button>
      <el-button type="primary" :loading="savingChannel" @click="saveChannel">保存</el-button>
    </template>
  </el-dialog>
</template>
