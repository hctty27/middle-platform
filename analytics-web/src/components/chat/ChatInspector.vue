<script setup lang="ts">
import { computed } from 'vue'
import { ElMessage } from 'element-plus'
import { copyToClipboard } from '../../utils/clipboard'
import {
  type ChatRecord,
  formatBeijingDateTime,
  formatRechargeYuan,
  getChatTypeMeta,
  splitHighlightedSegments
} from './types'

const props = defineProps<{
  record: ChatRecord | null
  keyword: string
  watchwords: string[]
  drawerMode?: boolean
}>()

const emit = defineEmits<{
  close: []
  pivotRole: [roleId: string, includeRecipient: boolean]
  pivotIp: [ip: string]
  context: [row: ChatRecord]
  pivotServer: [serverId: string]
}>()

const contextReason = computed(() => {
  const row = props.record
  if (!row?.senderServerId.trim() || !row.channelAppId || !row.eventTimeMs) return '缺少区服、渠道或时间信息'
  if (row.chatType === 'local') return ''
  if (row.chatType === 'family') return row.familyId?.trim() ? '' : '缺少帮派 ID'
  if (row.chatType === 'private') {
    return row.senderRoleId.trim() && row.recipientRoleId?.trim() && row.recipientServerId?.trim() ? '' : '私聊双方的角色或区服 ID 不完整'
  }
  return '无法确定跨服会话范围'
})

function chatTagType(chatType: string): 'warning' | 'info' | 'primary' | 'success' {
  if (chatType === 'private') return 'warning'
  if (chatType === 'family') return 'info'
  if (chatType === 'cross_server') return 'success'
  return 'primary'
}

const meta = computed(() => props.record ? getChatTypeMeta(props.record.chatType) : null)
const segments = computed(() =>
  props.record ? splitHighlightedSegments(props.record.content, props.keyword, props.watchwords) : []
)
const rechargeText = computed(() => formatRechargeYuan(props.record?.senderRechargeCent) || '未上报')

async function copyText(text: string | undefined, label: string) {
  if (!text) return
  const ok = await copyToClipboard(text)
  if (ok) ElMessage.success(`已复制${label}`)
  else ElMessage.warning('复制失败，请手动复制')
}
</script>

<template>
  <aside v-if="record" class="aw-panel aw-panel--compact chat-inspector" :class="{ 'in-drawer': drawerMode }">
    <header v-if="!drawerMode" class="aw-panel-head">
      <div class="inspector-title">
        <el-tag v-if="meta" size="small" :type="chatTagType(record.chatType)" effect="plain">{{ meta.label }}</el-tag>
        <el-tag size="small" :type="record.env === 'prod' ? 'success' : 'warning'" effect="plain">
          {{ record.env === 'prod' ? '正式' : '测试' }}
        </el-tag>
        <span class="aw-num inspector-time">{{ formatBeijingDateTime(record.eventTimeMs) }}</span>
      </div>
      <el-button link size="small" @click="emit('close')">关闭</el-button>
    </header>

    <div class="inspector-scroll">
      <section class="inspector-sec">
        <div class="sec-head">
          <span>聊天内容</span>
          <el-button link type="primary" size="small" @click="copyText(record.content, '聊天内容')">复制</el-button>
        </div>
        <div class="inspector-content">
          <template v-for="(seg, idx) in segments" :key="idx">
            <mark v-if="seg.kind === 'watchword'" class="hl-watch">{{ seg.text }}</mark>
            <mark v-else-if="seg.kind === 'keyword'" class="hl-key">{{ seg.text }}</mark>
            <template v-else>{{ seg.text }}</template>
          </template>
        </div>
        <div class="aw-panel-sub">
          渠道：{{ record.channelAppName }} ({{ record.channelAppCode }}) · 入库 {{ formatBeijingDateTime(record.createdAt) }}
        </div>
        <div class="pivot-actions">
          <el-button size="small" type="primary" plain :disabled="!!contextReason" @click="emit('context', record)">查看上下文</el-button>
        </div>
        <div v-if="contextReason" class="aw-panel-sub">{{ contextReason }}，无法查看上下文。</div>
      </section>

      <section class="inspector-sec">
        <div class="sec-head">
          <span>发送方档案</span>
          <span class="aw-num muted">Lv.{{ record.senderRoleLevel }} · VIP{{ record.senderVipLevel }}</span>
        </div>
        <dl class="kv-grid">
          <dt>角色名</dt>
          <dd>
            <button type="button" class="copy-chip" @click="copyText(record.senderRoleName, '角色名')">{{ record.senderRoleName }}</button>
          </dd>
          <dt>角色 ID</dt>
          <dd>
            <button type="button" class="copy-chip aw-mono" @click="copyText(record.senderRoleId, '角色 ID')">{{ record.senderRoleId }}</button>
          </dd>
          <dt>openId</dt>
          <dd>
            <button type="button" class="copy-chip aw-mono" @click="copyText(record.senderOpenId, 'openId')">{{ record.senderOpenId }}</button>
          </dd>
          <dt>原始区服</dt>
          <dd>{{ record.senderServerName }} ({{ record.senderServerId }})</dd>
          <dt>累计充值</dt>
          <dd class="aw-mono">{{ rechargeText }}</dd>
          <dt>IP 地址</dt>
          <dd>
            <button v-if="record.senderIp" type="button" class="copy-chip aw-mono" @click="copyText(record.senderIp, 'IP')">{{ record.senderIp }}</button>
            <span v-else class="muted">未上报</span>
          </dd>
        </dl>
      </section>

      <section v-if="record.chatType === 'private' && record.recipientRoleId" class="inspector-sec">
        <div class="sec-head"><span>私聊接收方</span></div>
        <dl class="kv-grid">
          <dt>角色名</dt>
          <dd>{{ record.recipientRoleName || '—' }}</dd>
          <dt>角色 ID</dt>
          <dd>
            <button type="button" class="copy-chip aw-mono" @click="copyText(record.recipientRoleId, '接收方角色 ID')">{{ record.recipientRoleId }}</button>
          </dd>
          <dt>openId</dt>
          <dd class="aw-mono">{{ record.recipientOpenId || '—' }}</dd>
          <dt>区服</dt>
          <dd>{{ record.recipientServerName || '—' }} ({{ record.recipientServerId || '—' }})</dd>
        </dl>
      </section>

      <section v-else-if="record.chatType === 'family' && (record.familyName || record.familyId)" class="inspector-sec">
        <div class="sec-head"><span>帮派信息</span></div>
        <dl class="kv-grid">
          <dt>帮派名称</dt>
          <dd>{{ record.familyName || '—' }}</dd>
          <dt>帮派 ID</dt>
          <dd class="aw-mono">{{ record.familyId || '—' }}</dd>
        </dl>
      </section>

      <section class="inspector-sec">
        <div class="sec-head"><span>快捷溯源</span></div>
        <div class="pivot-actions">
          <el-button size="small" @click="emit('pivotRole', record.senderRoleId, false)">只看此人发言</el-button>
          <el-button size="small" @click="emit('pivotRole', record.senderRoleId, true)">查全部收发</el-button>
          <el-button v-if="record.senderIp" size="small" @click="emit('pivotIp', record.senderIp)">查同 IP</el-button>
          <el-button size="small" @click="emit('pivotServer', record.senderServerId)">只看该区服</el-button>
        </div>
      </section>
    </div>
  </aside>
</template>

<style scoped>
.chat-inspector {
  display: flex;
  flex-direction: column;
  width: 344px;
  flex-shrink: 0;
  min-height: 0;
}
.chat-inspector.in-drawer {
  width: 100%;
  border: 0;
  border-radius: 0;
  box-shadow: none;
  height: 100%;
}
.inspector-title {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex-wrap: wrap;
}
.inspector-time {
  font-size: 11.5px;
  color: var(--aw-ink-3);
}
.inspector-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
}
.inspector-sec {
  padding: 10px 14px;
  border-bottom: 1px solid var(--aw-line);
}
.inspector-sec:last-child {
  border-bottom: 0;
}
.sec-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 7px;
  font-size: 12px;
  font-weight: 600;
  color: var(--aw-ink-2);
}
.inspector-content {
  font-size: 13px;
  line-height: 1.6;
  color: var(--aw-ink);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  background: var(--aw-surface-muted);
  border: 1px solid var(--aw-line);
  border-radius: var(--aw-radius);
  padding: 8px 10px;
}
.kv-grid {
  display: grid;
  grid-template-columns: 64px minmax(0, 1fr);
  gap: 5px 8px;
  margin: 0;
  font-size: 12px;
}
.kv-grid dt {
  color: var(--aw-ink-3);
}
.kv-grid dd {
  margin: 0;
  color: var(--aw-ink);
  overflow-wrap: anywhere;
}
.copy-chip {
  border: 0;
  padding: 0 4px;
  margin: 0 -4px;
  border-radius: var(--aw-radius-sm);
  background: transparent;
  color: var(--aw-ink);
  text-align: left;
  cursor: pointer;
}
.copy-chip:hover {
  background: var(--aw-accent-soft);
  color: var(--aw-accent);
}
.muted {
  color: var(--aw-ink-3);
  font-weight: 400;
  font-size: 11.5px;
}
.pivot-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 8px;
}
.pivot-actions .el-button {
  margin-left: 0;
}
.hl-key {
  background: #fef08a;
  color: var(--aw-ink);
  padding: 0 2px;
  border-radius: 3px;
}
.hl-watch {
  background: var(--aw-danger-soft);
  color: var(--aw-danger);
  font-weight: 600;
  padding: 0 2px;
  border-radius: 3px;
}
</style>
