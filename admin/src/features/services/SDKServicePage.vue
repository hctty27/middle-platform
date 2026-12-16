<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { sdkAdminApi, apiErrorMessage } from '../../api/http'

interface SDKService {
  id: number
  code: string
  name: string
  description: string
  enabled: boolean
}

const items = ref<SDKService[]>([])
const loading = ref(false)
const savingId = ref<number | null>(null)

async function load() {
  loading.value = true
  try {
    const { data } = await sdkAdminApi.get<SDKService[]>('/admin/services')
    items.value = data
  } catch (error) {
    ElMessage.error(apiErrorMessage(error, '加载服务目录失败'))
  } finally {
    loading.value = false
  }
}

async function updateService(service: SDKService, enabled: boolean | string | number) {
  if (savingId.value !== null) return
  const next = Boolean(enabled)
  savingId.value = service.id
  try {
    await sdkAdminApi.put('/admin/services/' + service.id, { enabled: next })
    service.enabled = next
    ElMessage.success('全局服务开关已保存')
  } catch (error) {
    service.enabled = !next
    ElMessage.error(apiErrorMessage(error, '更新全局服务开关失败'))
  } finally {
    savingId.value = null
  }
}

onMounted(() => void load())
</script>

<template>
  <main class="mp-page">
    <div class="mp-page-header">
      <div>
        <h1>服务管理</h1>
        <p>全局开关优先；新建渠道包的测试和正式环境均预置开启，可在渠道应用页面按环境调整。</p>
      </div>
      <el-button @click="load">刷新</el-button>
    </div>
    <section class="mp-surface mp-surface--padded mp-table-panel">
      <el-table height="100%" v-loading="loading" :data="items" stripe>
        <el-table-column prop="name" label="服务名称" min-width="140" />
        <el-table-column label="服务编码" min-width="180">
          <template #default="{ row }">
            <span class="mp-code">{{ row.code }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="description" label="说明" min-width="240" />
        <el-table-column label="全局状态" width="140" align="center">
          <template #default="{ row }">
            <el-switch :model-value="row.enabled" :loading="savingId === row.id"
                       :disabled="savingId !== null" @change="(value: boolean | string | number) => updateService(row, value)" />
          </template>
        </el-table-column>
      </el-table>
      <p class="mp-surface-note">存量渠道包不受影响，未配置的渠道环境开关仍按关闭处理。用户核验在全局或渠道环境开关关闭时不会调用平台。</p>
    </section>
  </main>
</template>
