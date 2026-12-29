<script setup lang="ts">
import { reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { extractErrorMessage } from '../../api/client'
import { mcpMonitorApi } from '../../api/mcpMonitorClient'
import type { NotifyChannel } from '../../types/mcpMonitor'

defineProps<{
  channels: NotifyChannel[]
  loading: boolean
}>()

const emit = defineEmits<{
  (e: 'changed'): void
}>()

const dialogVisible = ref(false)
const editingChannelId = ref<number | null>(null)
const savingChannel = ref(false)
const testingChannelId = ref<number | null>(null)
const channelForm = reactive({
  code: '',
  name: '',
  webhook_url: '',
  signing_secret: '',
  enabled: true,
  description: ''
})

function openCreate() {
  editingChannelId.value = null
  channelForm.code = ''
  channelForm.name = ''
  channelForm.webhook_url = ''
  channelForm.signing_secret = ''
  channelForm.enabled = true
  channelForm.description = ''
  dialogVisible.value = true
}

function openEdit(c: NotifyChannel) {
  editingChannelId.value = c.id
  channelForm.code = c.code ?? ''
  channelForm.name = c.name
  channelForm.webhook_url = ''
  channelForm.signing_secret = ''
  channelForm.enabled = c.enabled
  channelForm.description = c.description ?? ''
  dialogVisible.value = true
}

async function saveChannel() {
  if (!channelForm.code.trim() || !channelForm.name.trim()) {
    ElMessage.warning('请填写渠道别名 code 与显示名称')
    return
  }
  if (!editingChannelId.value && !channelForm.webhook_url.trim()) {
    ElMessage.warning('请填写飞书自定义机器人 Webhook URL')
    return
  }
  savingChannel.value = true
  try {
    if (editingChannelId.value) {
      await mcpMonitorApi.updateChannel(editingChannelId.value, {
        code: channelForm.code.trim(),
        name: channelForm.name.trim(),
        webhook_url: channelForm.webhook_url.trim() || undefined,
        signing_secret: channelForm.signing_secret.trim() ? channelForm.signing_secret.trim() : undefined,
        enabled: channelForm.enabled,
        description: channelForm.description.trim()
      })
      ElMessage.success('飞书渠道已更新')
    } else {
      await mcpMonitorApi.createChannel({
        code: channelForm.code.trim(),
        name: channelForm.name.trim(),
        webhook_url: channelForm.webhook_url.trim(),
        signing_secret: channelForm.signing_secret.trim(),
        enabled: channelForm.enabled,
        description: channelForm.description.trim()
      })
      ElMessage.success('飞书渠道已创建')
    }
    dialogVisible.value = false
    emit('changed')
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '保存飞书渠道失败'))
  } finally {
    savingChannel.value = false
  }
}

async function testChannel(c: NotifyChannel) {
  testingChannelId.value = c.id
  try {
    await mcpMonitorApi.testChannel(c.id)
    ElMessage.success(`已向「${c.name}」发送飞书测试卡片`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '测试推送失败'))
  } finally {
    testingChannelId.value = null
  }
}

async function removeChannel(c: NotifyChannel) {
  try {
    await ElMessageBox.confirm(`确认删除飞书渠道「${c.name}」？`, '删除确认', { type: 'warning' })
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
        <div class="aw-panel-title">飞书自定义机器人白名单</div>
        <div class="aw-panel-sub">AI 仅能看到渠道别名 <span class="aw-mono">code</span> 与名称，无法读取真实 Webhook 地址或加签 Secret。</div>
      </div>
    </div>
    <div class="aw-panel-body aw-table-fill">
      <el-table :data="channels" v-loading="loading" size="small" stripe height="100%" style="width: 100%;">
        <el-table-column prop="id" label="ID" width="60" />
        <el-table-column prop="code" label="AI 别名 (code)" min-width="160">
          <template #default="{ row }"><span class="aw-mono">{{ row.code }}</span></template>
        </el-table-column>
        <el-table-column prop="name" label="渠道名称" min-width="160" />
        <el-table-column prop="webhook_url" label="Webhook（已脱敏）" min-width="240">
          <template #default="{ row }"><span class="aw-mono" style="font-size: 12px;">{{ row.webhook_url }}</span></template>
        </el-table-column>
        <el-table-column label="加签" width="80">
          <template #default="{ row }"><el-tag size="small" :type="row.has_secret ? 'success' : 'warning'">{{ row.has_secret ? '已配置' : '未设' }}</el-tag></template>
        </el-table-column>
        <el-table-column label="启用" width="80">
          <template #default="{ row }"><el-tag size="small" :type="row.enabled ? 'success' : 'info'">{{ row.enabled ? '启用' : '停用' }}</el-tag></template>
        </el-table-column>
        <el-table-column prop="description" label="用途备注" min-width="160" />
        <el-table-column label="操作" width="180" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" size="small" :loading="testingChannelId === row.id" @click="testChannel(row)">发送测试卡片</el-button>
            <el-button link type="primary" size="small" @click="openEdit(row)">编辑</el-button>
            <el-button link type="danger" size="small" @click="removeChannel(row)">删除</el-button>
          </template>
        </el-table-column>
        <template #empty>
          <div class="aw-empty">
            <div class="aw-empty-title">尚未配置飞书通知渠道</div>
            <div class="aw-empty-desc">先添加飞书群自定义机器人（Webhook + 签名校验密钥），即可接收服务端告警推送、每日运营战报以及供 AI 绑定。</div>
            <el-button type="primary" size="small" @click="openCreate">新增飞书群机器人</el-button>
          </div>
        </template>
      </el-table>
    </div>
  </section>

  <el-dialog v-model="dialogVisible" :title="editingChannelId ? '编辑飞书群机器人' : '新增飞书群机器人'" width="540px">
    <el-alert
      type="info"
      show-icon
      :closable="false"
      style="margin-bottom: 14px;"
      title="在飞书群 → 设置 → 群机器人 → 添加自定义机器人 → 开启签名校验，复制 Webhook 与密钥填入下方"
    />
    <el-form label-width="110px" size="small">
      <el-form-item label="AI 别名 code" required>
        <el-input v-model="channelForm.code" placeholder="例如：feishu_ops_alert（英文字母与下划线）" />
      </el-form-item>
      <el-form-item label="群显示名称" required>
        <el-input v-model="channelForm.name" placeholder="例如：运营告警群" />
      </el-form-item>
      <el-form-item label="Webhook URL" :required="!editingChannelId">
        <el-input v-model="channelForm.webhook_url" :placeholder="editingChannelId ? '留空表示不修改现有 Webhook' : 'https://open.feishu.cn/open-apis/bot/v2/hook/...'" />
      </el-form-item>
      <el-form-item label="加签 Secret">
        <el-input v-model="channelForm.signing_secret" show-password :placeholder="editingChannelId ? '留空表示不修改现有 Secret' : '飞书机器人安全设置 -> 签名校验密钥'" />
      </el-form-item>
      <el-form-item label="用途备注">
        <el-input v-model="channelForm.description" placeholder="例如：接收正式服/测试服异常告警与早报" />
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
