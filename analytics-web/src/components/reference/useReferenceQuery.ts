import { computed, ref, shallowRef, watch, type Ref } from 'vue'
import type { CommonFilter, GlobalContextState } from '../../types/analytics'

type DateFilter = CommonFilter & { start_date: string; end_date: string }

export function useReferenceQuery<P extends object, T>(
  props: { ctx: GlobalContextState; authenticated: boolean },
  localFilters: () => P | null,
  request: (filter: DateFilter & P) => Promise<T>,
  describeError: (err: unknown) => string,
  page?: Ref<number>
) {
  const data = shallowRef<T | null>(null)
  const loading = ref(false)
  const error = ref('')
  const refresh = ref(0)
  const filters = computed(() => {
    const { ctx } = props
    if (!props.authenticated || !ctx.gameId) return null
    const local = localFilters()
    if (!local) return null
    return {
      game_id: ctx.gameId,
      env: ctx.env || undefined,
      channel_app_ids: [...ctx.channelAppIds],
      server_ids: [...ctx.serverIds],
      start_date: ctx.dateRange[0],
      end_date: ctx.dateRange[1],
      ...local
    }
  })

  if (page) watch(filters, () => { page.value = 1 })
  watch([filters, refresh, () => page?.value], async ([filter], _, onCleanup) => {
    // 切换筛选、清空游戏、手动刷新或离开页面都使旧请求失效。
    let current = true
    onCleanup(() => { current = false })
    data.value = null
    error.value = ''
    loading.value = filter !== null
    if (!filter) return
    try {
      const result = await request(filter)
      if (current) data.value = result
    } catch (err) {
      if (current) error.value = describeError(err)
    } finally {
      if (current) loading.value = false
    }
  }, { immediate: true })

  return { data, loading, error, reload: () => { refresh.value++ } }
}
