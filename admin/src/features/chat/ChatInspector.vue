<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { apiErrorMessage, sdkAdminApi } from '../../api/http'
import {
  type ChatRecord,
  type ChatRecordDetail,
  formatBeijingDateTime,
  formatRechargeYuan,
  getChatTypeMeta,
  splitHighlightedSegments
} from './types'

const props = defineProps<{
  gameId: number | null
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
  events: [row: ChatRecord]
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

const showRawJson = ref(false)
const rawLoading = ref(false)
const rawDetail = ref<ChatRecordDetail | null>(null)
const rawError = ref('')

const meta = computed(() => props.record ? getChatTypeMeta(props.record.chatType) : null)
const segments = computed(() =>
  props.record ? splitHighlightedSegments(props.record.content, props.keyword, props.watchwords) : []
)
const rechargeText = computed(() => formatRechargeYuan(props.record?.senderRechargeCent) || '未上报')
const rawJsonText = computed(() => rawDetail.value ? JSON.stringify(rawDetail.value.rawData, null, 2) : '')

watch(() => props.record?.id, () => {
  showRawJson.value = false
  rawDetail.value = null
  rawError.value = ''
})

async function copyText(text: string | undefined, label: string) {
  if (!text) return
  try {
    await navigator.clipboard.writeText(text)
    ElMessage.success(`已复制${label}`)
  } catch {
    ElMessage.warning('复制失败，请手动复制')
  }
}

async function toggleRawJson() {
  if (showRawJson.value) {
    showRawJson.value = false
    return
  }
  showRawJson.value = true
  if (rawDetail.value || !props.record || !props.gameId) return
  rawLoading.value = true
  rawError.value = ''
  try {
    const { data } = await sdkAdminApi.get<{ data: ChatRecordDetail }>(
      `/admin/chat-records/${encodeURIComponent(props.record.id)}`,
      { params: { gameId: props.gameId, env: props.record.env } }
    )
    rawDetail.value = data.data
  } catch (error) {
    rawError.value = apiErrorMessage(error, '加载原始 JSON 失败')
  } finally {
    rawLoading.value = false
  }
}
</script>

<template>
  <aside v-if="record" class="chat-inspector" :class="{ 'in-drawer': drawerMode }">
    <header class="inspector-head">
      <div class="inspector-title">
        <span
          v-if="meta"
          class="channel-pill"
          :style="{ color: meta.accent, backgroundColor: meta.bg, borderColor: meta.border }"
        >{{ meta.label }}</span>
        <el-tag size="small" :type="record.env === 'prod' ? 'success' : 'warning'" effect="plain">
          {{ record.env === 'prod' ? '正式' : '测试' }}
        </el-tag>
        <span class="inspector-time">{{ formatBeijingDateTime(record.eventTimeMs) }}</span>
      </div>
      <el-button v-if="!drawerMode" link size="small" @click="emit('close')">关闭</el-button>
    </header>

    <div class="inspector-scroll">
      <section class="inspector-card">
        <div class="card-label-row">
          <span>聊天内容</span>
          <el-button link type="primary" size="small" @click="copyText(record.content, '聊天内容')">复制内容</el-button>
        </div>
        <div class="inspector-content">
          <template v-for="(seg, idx) in segments" :key="idx">
            <mark v-if="seg.kind === 'watchword'" class="hl-watch">{{ seg.text }}</mark>
            <mark v-else-if="seg.kind === 'keyword'" class="hl-key">{{ seg.text }}</mark>
            <template v-else>{{ seg.text }}</template>
          </template>
        </div>
        <div class="inspector-submeta">
          <span>渠道包：{{ record.channelAppName }} ({{ record.channelAppCode }})</span>
          <span>入库：{{ formatBeijingDateTime(record.createdAt) }}</span>
        </div>
        <div class="pivot-actions">
          <el-button size="small" type="primary" plain :disabled="!!contextReason" @click="emit('context', record)">查看上下文</el-button>
          <el-button size="small" :disabled="!record.senderRoleId.trim() || !record.senderServerId.trim() || !record.channelAppId || !record.eventTimeMs" @click="emit('events', record)">查看发言人事件</el-button>
        </div>
        <div v-if="contextReason" class="inspector-submeta">{{ contextReason }}，无法查看上下文。</div>
      </section>

      <section class="inspector-card">
        <div class="card-label-row">
          <span>发送方档案</span>
          <span class="level-badge">Lv.{{ record.senderRoleLevel }} · VIP{{ record.senderVipLevel }}</span>
        </div>
        <dl class="kv-grid">
          <dt>角色名</dt>
          <dd>
            <button type="button" class="copy-chip" @click="copyText(record.senderRoleName, '角色名')">
              {{ record.senderRoleName }}
            </button>
          </dd>
          <dt>角色 ID</dt>
          <dd>
            <button type="button" class="copy-chip mono" @click="copyText(record.senderRoleId, '角色 ID')">
              {{ record.senderRoleId }}
            </button>
          </dd>
          <dt>openId</dt>
          <dd>
            <button type="button" class="copy-chip mono" @click="copyText(record.senderOpenId, 'openId')">
              {{ record.senderOpenId }}
            </button>
          </dd>
          <dt>原始区服</dt>
          <dd>{{ record.senderServerName }} ({{ record.senderServerId }})</dd>
          <dt>累计充值</dt>
          <dd class="mono">{{ rechargeText }}</dd>
          <dt>IP 地址</dt>
          <dd>
            <button v-if="record.senderIp" type="button" class="copy-chip mono" @click="copyText(record.senderIp, 'IP')">
              {{ record.senderIp }}
            </button>
            <span v-else class="muted">未上报</span>
          </dd>
        </dl>
      </section>

      <section v-if="record.chatType === 'private' && record.recipientRoleId" class="inspector-card">
        <div class="card-label-row"><span>私聊接收方</span></div>
        <dl class="kv-grid">
          <dt>角色名</dt>
          <dd>{{ record.recipientRoleName || '-' }}</dd>
          <dt>角色 ID</dt>
          <dd>
            <button type="button" class="copy-chip mono" @click="copyText(record.recipientRoleId, '接收方角色 ID')">
              {{ record.recipientRoleId }}
            </button>
          </dd>
          <dt>openId</dt>
          <dd class="mono">{{ record.recipientOpenId || '-' }}</dd>
          <dt>区服</dt>
          <dd>{{ record.recipientServerName || '-' }} ({{ record.recipientServerId || '-' }})</dd>
        </dl>
      </section>

      <section v-else-if="record.chatType === 'family' && (record.familyName || record.familyId)" class="inspector-card">
        <div class="card-label-row"><span>帮派信息</span></div>
        <dl class="kv-grid">
          <dt>帮派名称</dt>
          <dd>{{ record.familyName || '-' }}</dd>
          <dt>帮派 ID</dt>
          <dd class="mono">{{ record.familyId || '-' }}</dd>
        </dl>
      </section>

      <section class="inspector-card">
        <div class="card-label-row"><span>快捷溯源</span></div>
        <div class="pivot-actions">
          <el-button size="small" @click="emit('pivotRole', record.senderRoleId, false)">只看此人发言</el-button>
          <el-button size="small" @click="emit('pivotRole', record.senderRoleId, true)">查此人全部收发</el-button>
          <el-button
            v-if="record.senderIp"
            size="small"
            @click="emit('pivotIp', record.senderIp)"
          >查同 IP 发言</el-button>
          <el-button size="small" @click="emit('pivotServer', record.senderServerId)">只看该区服</el-button>
        </div>
      </section>

      <section class="inspector-card">
        <div class="card-label-row">
          <span>原始事件载荷</span>
          <div class="raw-actions">
            <el-button v-if="rawJsonText" link type="primary" size="small" @click="copyText(rawJsonText, '原始 JSON')">
              复制 JSON
            </el-button>
            <el-button link type="primary" size="small" @click="toggleRawJson">
              {{ showRawJson ? '收起' : '查看原始 JSON' }}
            </el-button>
          </div>
        </div>
        <div v-if="showRawJson" v-loading="rawLoading">
          <el-alert v-if="rawError" :title="rawError" type="error" :closable="false" />
          <pre v-else-if="rawJsonText" class="raw-json">{{ rawJsonText }}</pre>
        </div>
      </section>
    </div>
  </aside>
</template>

<style scoped>
.chat-inspector {
  display: flex;
  flex-direction: column;
  width: 372px;
  flex-shrink: 0;
  background: var(--mp-surface);
  border: 1px solid var(--mp-border);
  border-radius: 10px;
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.03);
  overflow: hidden;
  max-height: calc(100vh - 190px);
}
.chat-inspector.in-drawer {
  width: 100%;
  border: 0;
  border-radius: 0;
  box-shadow: none;
  max-height: none;
  height: 100%;
}
.inspector-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--mp-border-subtle);
  background: var(--mp-surface-subtle);
}
.inspector-title {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-wrap: wrap;
}
.inspector-time {
  font-size: 12px;
  color: #607087;
  font-variant-numeric: tabular-nums;
}
.inspector-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 14px 16px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.inspector-card {
  border: 1px solid var(--mp-border-subtle);
  border-radius: 8px;
  padding: 12px 13px;
  background: var(--mp-surface-subtle);
}
.card-label-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 8px;
  font-size: 12px;
  font-weight: 600;
  color: #5b6d85;
}
.level-badge {
  font-size: 11px;
  font-weight: 600;
  color: var(--mp-primary);
  background: var(--mp-primary-soft);
  padding: 2px 7px;
  border-radius: 999px;
}
.inspector-content {
  font-size: 14px;
  line-height: 1.65;
  color: #17253a;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  background: #fff;
  border: 1px solid #e8eef7;
  border-radius: 7px;
  padding: 10px 12px;
}
.inspector-submeta {
  display: flex;
  flex-direction: column;
  gap: 3px;
  margin-top: 8px;
  font-size: 11px;
  color: #7c8ca3;
}
.kv-grid {
  display: grid;
  grid-template-columns: 70px minmax(0, 1fr);
  gap: 7px 10px;
  margin: 0;
  font-size: 12px;
}
.kv-grid dt {
  color: #7c8ca3;
}
.kv-grid dd {
  margin: 0;
  color: #1d2d44;
  overflow-wrap: anywhere;
}
.copy-chip {
  border: 0;
  padding: 1px 6px;
  margin: -1px -6px;
  border-radius: 5px;
  background: transparent;
  color: #1d2d44;
  text-align: left;
  cursor: pointer;
}
.copy-chip:hover {
  background: #eef3ff;
  color: #2457d6;
}
.mono {
  font-family: var(--mp-font-mono);
}
.pivot-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 7px;
}
.pivot-actions .el-button {
  margin-left: 0;
}
.raw-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
.raw-json {
  margin: 6px 0 0;
  padding: 10px 12px;
  max-height: 280px;
  overflow: auto;
  border: 1px solid var(--mp-border);
  border-radius: 7px;
  background: var(--mp-surface);
  font-family: var(--mp-font-mono);
  font-size: 11px;
  line-height: 1.6;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.channel-pill {
  display: inline-flex;
  align-items: center;
  padding: 1px 7px;
  font-size: 11px;
  font-weight: 600;
  border: 1px solid;
  border-radius: 999px;
}
.hl-key {
  background: #fef08a;
  color: #17253a;
  padding: 0 2px;
  border-radius: 3px;
}
.hl-watch {
  background: #fee2e2;
  color: #b91c1c;
  font-weight: 600;
  padding: 0 2px;
  border-radius: 3px;
}
</style>
