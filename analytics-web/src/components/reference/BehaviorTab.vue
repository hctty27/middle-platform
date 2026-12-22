<script setup lang="ts">
import { ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import type {
  BehaviorScope,
  GlobalContextState,
  LevelDistributionPayload,
  OnlineDurationPayload,
  ProfessionStatsPayload,
  StageFunnelPayload
} from '../../types/analytics'
import { formatInt, formatPercent, formatYuan, formatYuanFromCent } from '../../utils/format'

const props = defineProps<{ ctx: GlobalContextState; authenticated: boolean }>()

const subTab = ref<'online' | 'levels' | 'stages' | 'professions'>('online')
const scope = ref<BehaviorScope>('created')
const churnDays = ref(7)
const stageSearch = ref('')
const stagePage = ref(1)
const loading = ref(false)

const onlineData = ref<OnlineDurationPayload | null>(null)
const levelData = ref<LevelDistributionPayload | null>(null)
const stageData = ref<StageFunnelPayload | null>(null)
const profData = ref<ProfessionStatsPayload | null>(null)
let seq = 0

async function load() {
  if (!props.authenticated || !props.ctx.gameId) return
  const curSeq = ++seq
  loading.value = true
  try {
    const base = {
      game_id: props.ctx.gameId,
      env: props.ctx.env || undefined,
      channel_app_ids: props.ctx.channelAppIds,
      server_ids: props.ctx.serverIds,
      start_date: props.ctx.dateRange[0],
      end_date: props.ctx.dateRange[1]
    }
    if (subTab.value === 'online') {
      const res = await analyticsApi.getOnlineDuration(base)
      if (curSeq === seq) onlineData.value = res
    } else if (subTab.value === 'levels') {
      const res = await analyticsApi.getLevelDistribution({ ...base, scope: scope.value, churn_days: churnDays.value, bucket_size: 10, page: 1, page_size: 50 })
      if (curSeq === seq) levelData.value = res
    } else if (subTab.value === 'stages') {
      const res = await analyticsApi.getStageFunnel({ ...base, scope: scope.value, churn_days: churnDays.value, search: stageSearch.value, page: stagePage.value, page_size: 20 })
      if (curSeq === seq) stageData.value = res
    } else {
      const res = await analyticsApi.getProfessionStats({ ...base, scope: scope.value, churn_days: churnDays.value })
      if (curSeq === seq) profData.value = res
    }
  } catch (err) {
    if (curSeq === seq) ElMessage.error(extractErrorMessage(err, '加载行为与流失分析失败'))
  } finally {
    if (curSeq === seq) loading.value = false
  }
}

watch(() => [props.authenticated, props.ctx.gameId, props.ctx.env, props.ctx.channelAppIds.join(','), props.ctx.serverIds.join(','), props.ctx.dateRange[0], props.ctx.dateRange[1], subTab.value, scope.value, churnDays.value, stagePage.value], () => { void load() }, { immediate: true })
defineExpose({ reload: load })
</script>

<template>
  <div style="display: flex; flex-direction: column; gap: 12px;">
    <div class="aw-toolbar" style="justify-content: space-between;">
      <div class="aw-tabs">
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': subTab === 'online' }" @click="subTab = 'online'">在线时长</button>
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': subTab === 'levels' }" @click="subTab = 'levels'">等级分布</button>
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': subTab === 'stages' }" @click="subTab = 'stages'">关卡漏斗</button>
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': subTab === 'professions' }" @click="subTab = 'professions'">职业分布</button>
      </div>
      <div v-if="subTab !== 'online'" class="aw-toolbar">
        <el-select v-model="scope" size="small" style="width: 108px;">
          <el-option value="created" label="创角角色" />
          <el-option value="active" label="活跃角色" />
        </el-select>
        <el-select v-model="churnDays" size="small" style="width: 118px;">
          <el-option :value="3" label="3天未活流失" />
          <el-option :value="7" label="7天未活流失" />
          <el-option :value="14" label="14天未活流失" />
          <el-option :value="30" label="30天未活流失" />
        </el-select>
        <template v-if="subTab === 'stages'">
          <el-input v-model="stageSearch" size="small" placeholder="搜索关卡" clearable style="width: 140px;" @keyup.enter="stagePage = 1; load()" @clear="stagePage = 1; load()" />
          <el-button size="small" @click="stagePage = 1; load()">搜索</el-button>
        </template>
      </div>
    </div>

    <div v-if="subTab === 'online'" style="display: flex; flex-direction: column; gap: 12px;">
      <div v-if="onlineData" class="aw-ledger">
        <div class="aw-ledger-cell"><div class="aw-ledger-label">人均在线时长</div><div class="aw-ledger-value">{{ onlineData.summary.avg_online_minutes.toFixed(1) }}m</div></div>
        <div class="aw-ledger-cell"><div class="aw-ledger-label">时长中位数</div><div class="aw-ledger-value">{{ onlineData.summary.median_online_minutes.toFixed(1) }}m</div></div>
        <div class="aw-ledger-cell"><div class="aw-ledger-label">P90 在线时长</div><div class="aw-ledger-value">{{ onlineData.summary.p90_online_minutes.toFixed(1) }}m</div></div>
        <div class="aw-ledger-cell"><div class="aw-ledger-label">日均登录次数</div><div class="aw-ledger-value">{{ onlineData.summary.avg_daily_logins.toFixed(2) }}</div></div>
      </div>
      <section class="aw-panel">
        <div class="aw-panel-body" style="padding: 0;">
          <el-table :data="onlineData?.buckets ?? []" v-loading="loading" size="small" border style="width: 100%;">
            <el-table-column prop="label" label="在线时长区间" min-width="150" />
            <el-table-column prop="user_days" label="活跃人次" align="right"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.user_days) }}</span></template></el-table-column>
            <el-table-column prop="share" label="占比" align="right"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.share) }}</span></template></el-table-column>
          </el-table>
        </div>
      </section>
    </div>

    <section v-else-if="subTab === 'levels'" class="aw-panel">
      <div class="aw-panel-body" style="padding: 0;">
        <el-table :data="levelData?.rows ?? []" v-loading="loading" size="small" border max-height="520" style="width: 100%;">
          <el-table-column prop="bucket_label" label="等级段" width="120" />
          <el-table-column prop="role_count" label="角色数" align="right"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.role_count) }}</span></template></el-table-column>
          <el-table-column prop="role_share" label="占比" align="right"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.role_share) }}</span></template></el-table-column>
          <el-table-column prop="active_roles" label="仍活跃" align="right"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.active_roles) }}</span></template></el-table-column>
          <el-table-column prop="churned_roles" label="流失" align="right"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.churned_roles) }}</span></template></el-table-column>
          <el-table-column prop="churn_rate" label="流失率" align="right"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.churn_rate) }}</span></template></el-table-column>
          <el-table-column prop="paying_roles" label="付费角色" align="right"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.paying_roles) }}</span></template></el-table-column>
          <el-table-column prop="paying_share" label="付费率" align="right"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.paying_share) }}</span></template></el-table-column>
        </el-table>
      </div>
    </section>

    <section v-else-if="subTab === 'stages'" class="aw-panel">
      <div class="aw-panel-body" style="padding: 0;">
        <el-table :data="stageData?.rows ?? []" v-loading="loading" size="small" border max-height="460" style="width: 100%;">
          <el-table-column prop="stage_label" label="关卡" min-width="140" />
          <el-table-column prop="reached_roles" label="到达角色" align="right"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.reached_roles) }}</span></template></el-table-column>
          <el-table-column prop="reach_rate" label="到达率" align="right"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.reach_rate) }}</span></template></el-table-column>
          <el-table-column prop="stopped_roles" label="停留角色" align="right"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.stopped_roles) }}</span></template></el-table-column>
          <el-table-column prop="dropoff_rate" label="滞留率" align="right"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.dropoff_rate) }}</span></template></el-table-column>
          <el-table-column prop="churn_rate" label="流失率" align="right"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.churn_rate) }}</span></template></el-table-column>
        </el-table>
        <div style="display: flex; justify-content: flex-end; padding: 10px 14px; border-top: 1px solid var(--aw-line);">
          <el-pagination v-model:current-page="stagePage" :page-size="20" layout="total, prev, pager, next" :total="stageData?.total_stages ?? 0" size="small" />
        </div>
      </div>
    </section>

    <section v-else class="aw-panel">
      <div class="aw-panel-body" style="padding: 0;">
        <el-table :data="profData?.rows ?? []" v-loading="loading" size="small" border style="width: 100%;">
          <el-table-column prop="profession_name" label="职业" min-width="130" />
          <el-table-column prop="role_count" label="角色数" align="right"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.role_count) }}</span></template></el-table-column>
          <el-table-column prop="role_share" label="占比" align="right"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.role_share) }}</span></template></el-table-column>
          <el-table-column prop="churn_rate" label="流失率" align="right"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.churn_rate) }}</span></template></el-table-column>
          <el-table-column prop="pay_rate" label="付费率" align="right"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.pay_rate) }}</span></template></el-table-column>
          <el-table-column prop="revenue_cent" label="充值(元)" align="right"><template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.revenue_cent) }}</span></template></el-table-column>
          <el-table-column prop="arpu" label="ARPU" align="right"><template #default="{ row }"><span class="aw-num">¥{{ formatYuan(row.arpu) }}</span></template></el-table-column>
          <el-table-column prop="arppu" label="ARPPU" align="right"><template #default="{ row }"><span class="aw-num">¥{{ formatYuan(row.arppu) }}</span></template></el-table-column>
        </el-table>
      </div>
    </section>
  </div>
</template>
