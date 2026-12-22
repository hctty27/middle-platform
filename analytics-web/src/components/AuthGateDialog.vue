<script setup lang="ts">
import { ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { authMode, setAccessSecret, setSsoToken } from '../auth/authStore'

const props = defineProps<{ visible: boolean }>()
const emit = defineEmits<{
  (e: 'update:visible', val: boolean): void
  (e: 'authenticated'): void
}>()

const mode = authMode()
const inputValue = ref('')
const errText = ref('')

watch(() => props.visible, open => {
  if (open) errText.value = ''
})

function submit() {
  errText.value = ''
  try {
    if (mode === 'sso_jwt') {
      if (!inputValue.value.trim()) {
        errText.value = '请输入 SSO Bearer Token'
        return
      }
      setSsoToken(inputValue.value)
    } else {
      setAccessSecret(inputValue.value)
    }
    inputValue.value = ''
    ElMessage.success('连接凭证已保存至当前会话')
    emit('authenticated')
    emit('update:visible', false)
  } catch (err) {
    errText.value = err instanceof Error ? err.message : '凭证校验失败'
  }
}
</script>

<template>
  <el-dialog
    :model-value="visible"
    title="连接分析服务"
    width="440px"
    :close-on-click-modal="false"
    @update:model-value="(val: boolean) => emit('update:visible', val)"
  >
    <div style="display: flex; flex-direction: column; gap: 10px;">
      <div style="color: var(--aw-ink-2); font-size: 12.5px;">
        <template v-if="mode === 'sso_jwt'">
          当前运行模式为 <strong>sso_jwt</strong>（预留公司 SSO 接入）。临时调试可填入有效 JWT Token。
        </template>
        <template v-else>
          当前运行模式为 <strong>HMAC 签名</strong>（密钥仅保存在浏览器 <span class="aw-mono">sessionStorage</span>，关闭标签页即清除，至少 32 字节）。
        </template>
      </div>
      <el-input
        v-model="inputValue"
        type="password"
        show-password
        :placeholder="mode === 'sso_jwt' ? '粘贴 SSO JWT Token' : '输入访问密钥（ADMIN_AUTH_SECRET）'"
        @keyup.enter="submit"
      />
      <div v-if="errText" style="color: var(--aw-danger); font-size: 12px;">{{ errText }}</div>
    </div>
    <template #footer>
      <el-button @click="emit('update:visible', false)">取消</el-button>
      <el-button type="primary" @click="submit">连接</el-button>
    </template>
  </el-dialog>
</template>
