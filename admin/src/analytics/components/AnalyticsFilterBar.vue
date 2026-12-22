<script setup lang="ts">
import { computed } from 'vue'
import type {
  ChannelAppOption,
  EnvOption,
  GameOption,
  ServerOption
} from '../types/analytics'
import { shanghaiDateString, shanghaiMonthStartString } from '../utils/format'

const props = withDefaults(defineProps<{
  games: GameOption[]
  envs: EnvOption[]
  channelApps: ChannelAppOption[]
  servers: ServerOption[]
  gameId: number | null
  env: string
  channelAppIds: number[]
  serverIds: string[]
  mode: 'single-date' | 'date-range'
  date?: string
  dateRange?: [string, string]
  loading?: boolean
  filtersLoading?: boolean
}>(), {
  date: '',
  dateRange: () => ['', ''],
  loading: false,
  filtersLoading: false
})

const emit = defineEmits<{
  'update:gameId': [value: number | null]
  'update:env': [value: string]
  'update:channelAppIds': [value: number[]]
  'update:serverIds': [value: string[]]
  'update:date': [value: string]
  'update:dateRange': [value: [string, string]]
  refresh: []
}>()

const rangeShortcuts = computed(() => [
  {
    text: '近 7 天',
    value: () => [shanghaiDateString(-6), shanghaiDateString(0)]
  },
  {
    text: '近 14 天',
    value: () => [shanghaiDateString(-13), shanghaiDateString(0)]
  },
  {
    text: '近 30 天',
    value: () => [shanghaiDateString(-29), shanghaiDateString(0)]
  },
  {
    text: '本月',
    value: () => [shanghaiMonthStartString(), shanghaiDateString(0)]
  }
])
</script>

<template>
  <div class="oa-filter-bar">
    <el-select
      :model-value="gameId"
      filterable
      placeholder="选择游戏"
      style="width: 170px"
      :loading="filtersLoading"
      @update:model-value="(val: number | null | undefined) => emit('update:gameId', val ?? null)"
    >
      <el-option
        v-for="g in games"
        :key="g.id"
        :value="g.id"
        :label="g.name"
      />
    </el-select>

    <el-select
      :model-value="env"
      placeholder="全部环境"
      style="width: 132px"
      @update:model-value="(val: string | null | undefined) => emit('update:env', val ?? '')"
    >
      <el-option
        v-for="item in envs"
        :key="item.value || '__all__'"
        :value="item.value"
        :label="item.label"
      />
    </el-select>

    <el-select
      :model-value="channelAppIds"
      multiple
      collapse-tags
      collapse-tags-tooltip
      clearable
      filterable
      placeholder="全部渠道包"
      style="width: 185px"
      @update:model-value="(val: number[] | null | undefined) => emit('update:channelAppIds', val ?? [])"
    >
      <el-option
        v-for="app in channelApps"
        :key="app.id"
        :value="app.id"
        :label="app.name"
      />
    </el-select>

    <el-select
      :model-value="serverIds"
      multiple
      collapse-tags
      collapse-tags-tooltip
      clearable
      filterable
      placeholder="全部区服"
      style="width: 185px"
      @update:model-value="(val: string[] | null | undefined) => emit('update:serverIds', val ?? [])"
    >
      <el-option
        v-for="srv in servers"
        :key="srv.server_id"
        :value="srv.server_id"
        :label="srv.server_name"
      />
    </el-select>

    <el-date-picker
      v-if="mode === 'single-date'"
      :model-value="date"
      type="date"
      value-format="YYYY-MM-DD"
      :clearable="false"
      placeholder="选择日期"
      style="width: 142px"
      @update:model-value="(val: string | number | Date | null | undefined) => emit('update:date', String(val || shanghaiDateString(0)))"
    />

    <el-date-picker
      v-else
      :model-value="dateRange"
      type="daterange"
      value-format="YYYY-MM-DD"
      range-separator="至"
      start-placeholder="开始日期"
      end-placeholder="结束日期"
      :clearable="false"
      :shortcuts="rangeShortcuts"
      style="width: 248px"
      @update:model-value="(val: unknown) => { if (Array.isArray(val) && val.length === 2) emit('update:dateRange', [String(val[0]), String(val[1])]) }"
    />

    <slot name="extra" />

    <div class="oa-filter-spacer" />

    <el-button type="primary" plain :loading="loading" @click="emit('refresh')">刷新</el-button>
  </div>
</template>
