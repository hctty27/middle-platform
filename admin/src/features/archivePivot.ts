interface ArchivePivot {
  target: 'event_records' | 'chat_monitor'
  gameId: number
  channelAppId: number
  env: 'prod' | 'test'
  roleId: string
  serverId: string
  at: number
}

// Keep player identifiers out of URLs and browser storage.
let pending: ArchivePivot | undefined
export function setPivot(pivot: ArchivePivot) {
  pending = pivot
  window.setTimeout(() => { if (pending === pivot) pending = undefined }, 10000)
}

export function takePivot(target: ArchivePivot['target'], gameId: number) {
  const pivot = pending
  pending = undefined
  if (pivot?.target === target && pivot.gameId === gameId && pivot.roleId && pivot.serverId && Number.isFinite(pivot.at)) return pivot
}
