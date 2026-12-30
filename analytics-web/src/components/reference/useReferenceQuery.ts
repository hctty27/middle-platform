import { datedFilter } from '../../utils/filters.ts'
import { computed, getCurrentInstance, onActivated, onDeactivated, ref, shallowRef, watch, type Ref } from 'vue'
import type { CommonFilter, GlobalContextState } from '../../types/analytics'

type DateFilter = CommonFilter & { start_date: string; end_date: string }

export function useReferenceQuery<P extends object, T>(
  props: { ctx: GlobalContextState; authenticated: boolean },
  localFilters: () => P | null,
  request: (filter: DateFilter & P, signal: AbortSignal) => Promise<T>,
  describeError: (err: unknown) => string,
  page?: Ref<number>
) {
  const data = shallowRef<T | null>(null)
  const loading = ref(false)
  const error = ref('')
  const refresh = ref(0)
  const active = ref(true)
  let activeController: AbortController | null = null
  let pendingReload = false

  if (getCurrentInstance()) {
    onActivated(() => {
      active.value = true
      if (pendingReload) {
        pendingReload = false
        refresh.value++
      }
    })
    onDeactivated(() => {
      active.value = false
      if (activeController) {
        activeController.abort()
        activeController = null
        if (loading.value) pendingReload = true
        loading.value = false
      }
    })
  }

  const filters = computed(() => {
    const { ctx } = props
    if (!props.authenticated || !ctx.gameId) return null
    const local = localFilters()
    if (!local) return null
    return {
      ...datedFilter(ctx),
      ...local
    }
  })

  if (page) watch(filters, () => { page.value = 1 })
  watch([filters, refresh, () => page?.value], async ([filter], _, onCleanup) => {
    // 失活（KeepAlive 切到其他 Tab）时不发后台请求，等重新激活时再按需拉取。
    if (!active.value) {
      data.value = null
      error.value = ''
      loading.value = false
      pendingReload = filter !== null
      return
    }
    // 切换筛选、清空游戏、手动刷新或离开页面都主动 abort 在途 HTTP 请求，联动取消后端 ClickHouse 查询。
    let current = true
    const controller = new AbortController()
    activeController = controller
    onCleanup(() => {
      current = false
      if (activeController === controller) activeController = null
      controller.abort()
    })
    data.value = null
    error.value = ''
    loading.value = filter !== null
    if (!filter) return
    try {
      const result = await request(filter, controller.signal)
      if (current) data.value = result
    } catch (err) {
      if (current && !controller.signal.aborted) error.value = describeError(err)
    } finally {
      if (current) {
        if (activeController === controller) activeController = null
        loading.value = false
      }
    }
  }, { immediate: true })

  return { data, loading, error, reload: () => { refresh.value++ } }
}
