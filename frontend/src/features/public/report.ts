import { reactive } from 'vue'

/** What a report is about (`ReportCreate.targetKind` and its details, m5-design §6.1). */
export interface ReportTarget {
  kind: 'page' | 'live' | 'auction' | 'lot' | 'nickname'
  auctionId?: string
  lotNumber?: number
  /** The lot name or nickname as shown. */
  text?: string
  /** For a lot: its nicknames, so the form can point at one of them instead. */
  nicknames?: string[]
}

/**
 * The report dialog of the public pages: one per page, opened from the footer ("Report") or a
 * lot's "Report" item. `PublicLayout` renders it (loaded on first use).
 */
export const reportState = reactive<{ open: boolean; handle: string; target?: ReportTarget }>({
  open: false,
  handle: '',
})

export function openReport(handle: string, target: ReportTarget) {
  reportState.handle = handle
  reportState.target = target
  reportState.open = true
}

export function closeReport() {
  reportState.open = false
  reportState.handle = ''
  reportState.target = undefined
}
