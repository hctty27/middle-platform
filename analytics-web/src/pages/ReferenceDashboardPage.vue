<script setup lang="ts">
import { ref, watch } from 'vue'
import { can } from '../auth/authStore'
import type { GlobalContextState } from '../types/analytics'
import RealtimeTab from '../components/reference/RealtimeTab.vue'
import OverviewTab from '../components/reference/OverviewTab.vue'
import RetentionTab from '../components/reference/RetentionTab.vue'
import LtvTab from '../components/reference/LtvTab.vue'
import RevenueTab from '../components/reference/RevenueTab.vue'
import BehaviorTab from '../components/reference/BehaviorTab.vue'

export type ReferenceTabKey = 'realtime' | 'overview' | 'retention' | 'ltv' | 'revenue' | 'behavior'

const props = defineProps<{
  ctx: GlobalContextState
  authenticated: boolean
  initialTab?: ReferenceTabKey
}>()

const emit = defineEmits<{
  (e: 'ask-ai', prompt: string): void
}>()

const activeTab = ref<ReferenceTabKey>(props.initialTab ?? 'overview')
const rtRef = ref<InstanceType<typeof RealtimeTab> | null>(null)
const overviewRef = ref<InstanceType<typeof OverviewTab> | null>(null)
const retentionRef = ref<InstanceType<typeof RetentionTab> | null>(null)
const ltvRef = ref<InstanceType<typeof LtvTab> | null>(null)
const revenueRef = ref<InstanceType<typeof RevenueTab> | null>(null)
const behaviorRef = ref<InstanceType<typeof BehaviorTab> | null>(null)

watch(() => props.initialTab, val => {
  if (val) activeTab.value = val
})

function askAiDeepDive() {
  const range = `${props.ctx.dateRange[0]} 至 ${props.ctx.dateRange[1]}`
  const map: Record<ReferenceTabKey, string> = {
    realtime: `帮我排查今日实时在线（CCU）与充值变化，指出表现最突出和下滑最明显的区服。`,
    overview: `基于核心大盘（${range}），帮我对比上一周期分析充值、新增注册、新用户付费率/ARPU/ARPPU 和 10m/30m 留存的关键变化。`,
    retention: `基于留存分析（${range}），帮我分析按账号与按角色的留存差异，以及各付费区间（0元至1000+）用户的留存瓶颈。`,
    ltv: `基于累计 LTV 分群（${range}），帮我分析 LTV1/LTV3/LTV7/LTV30 的回本节奏与高贡献分群特征。`,
    revenue: `基于渠道与商品营收（${range}），帮我拆解渠道质量差异和 Top 10 商品/礼包的营收贡献结构，并绘图对比。`,
    behavior: `基于行为与流失（${range}），帮我找出等级分布流失高峰、关卡推进卡点以及不同职业的付费表现差异。`
  }
  emit('ask-ai', map[activeTab.value])
}

function reload() {
  switch (activeTab.value) {
    case 'realtime': void rtRef.value?.reload(); break
    case 'overview': void overviewRef.value?.reload(); break
    case 'retention': void retentionRef.value?.reload(); break
    case 'ltv': void ltvRef.value?.reload(); break
    case 'revenue': void revenueRef.value?.reload(); break
    case 'behavior': void behaviorRef.value?.reload(); break
  }
}

defineExpose({ reload, setTab: (tab: ReferenceTabKey) => { activeTab.value = tab } })
</script>

<template>
  <div class="aw-fill-col">
    <div class="aw-toolbar" style="justify-content: space-between; flex-shrink: 0;">
      <div class="aw-tabs" style="flex-wrap: wrap;">
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'realtime' }" @click="activeTab = 'realtime'">实时盯盘</button>
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'overview' }" @click="activeTab = 'overview'">核心大盘</button>
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'retention' }" @click="activeTab = 'retention'">留存分析</button>
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'ltv' }" @click="activeTab = 'ltv'">累计 LTV</button>
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'revenue' }" @click="activeTab = 'revenue'">渠道与营收</button>
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'behavior' }" @click="activeTab = 'behavior'">行为与流失</button>
      </div>
      <div v-if="can('ai.use')" class="aw-toolbar">
        <el-button size="small" type="primary" plain :disabled="!authenticated || !ctx.gameId" @click="askAiDeepDive">
          <svg style="width: 13px; height: 13px; margin-right: 4px; vertical-align: -2px;" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <rect x="9" y="9" width="13" height="13" rx="2" />
            <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
          </svg>
          复制 AI 分析指令
        </el-button>
      </div>
    </div>

    <div v-if="!authenticated || !ctx.gameId" class="aw-panel-sub" role="status">
      {{ authenticated ? '请先在顶部选择游戏' : '请先连接分析服务' }}
    </div>
    <KeepAlive v-else>
      <RealtimeTab v-if="activeTab === 'realtime'" ref="rtRef" :ctx="ctx" :authenticated="authenticated" />
      <OverviewTab v-else-if="activeTab === 'overview'" ref="overviewRef" :ctx="ctx" :authenticated="authenticated" />
      <RetentionTab v-else-if="activeTab === 'retention'" ref="retentionRef" :ctx="ctx" :authenticated="authenticated" />
      <LtvTab v-else-if="activeTab === 'ltv'" ref="ltvRef" :ctx="ctx" :authenticated="authenticated" />
      <RevenueTab v-else-if="activeTab === 'revenue'" ref="revenueRef" :ctx="ctx" :authenticated="authenticated" />
      <BehaviorTab v-else ref="behaviorRef" :ctx="ctx" :authenticated="authenticated" />
    </KeepAlive>
  </div>
</template>

<style scoped>
:deep(.aw-reference-error) {
  padding: 10px 14px;
  color: var(--aw-danger);
  background: var(--aw-danger-soft);
  border-radius: var(--aw-radius);
}
</style>
