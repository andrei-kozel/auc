/**
 * What both headers of the board say and do (BoardTopBar on a desktop, PhoneHeader on a phone):
 * the auction's name, type, counts and connection, and what this viewer may change.
 */
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { BuiltinAuctionTypes, type CustomAuctionType } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { auctionTypeLabel, customPrefix } from './auctionTypes'
import { useAuctionStore } from './store'
import { useCapabilities } from './useCapabilities'
import { useCommand } from './useCommand'

export function useAuctionHeader(props: {
  /** Another streamer's auction: the wheel page spins the user's own one, so it is not offered. */
  readonly moderated?: boolean
  readonly customTypes?: CustomAuctionType[]
}) {
  const { t } = useI18n()
  const fmt = useFormat()
  const store = useAuctionStore()
  const caps = useCapabilities()

  const meta = computed(() => store.live?.meta)
  const typeText = computed(() => auctionTypeLabel(meta.value?.type, meta.value?.typeLabel, t))
  const lotsText = computed(() => fmt.count('lots', store.lotCount))
  const bidsText = computed(() => fmt.count('bids', store.bidCount))
  const metaText = computed(() => t('topBar.meta', { lots: lotsText.value, bids: bidsText.value }))

  const canRename = computed(() => store.isLive && caps.canCommand('auction.rename'))
  const canRetype = computed(() => store.isLive && caps.canCommand('auction.setType'))
  const canSpin = computed(() => !props.moderated && caps.canCommand('wheel.spin'))
  const canEnd = computed(() => store.isLive && caps.canCommand('auction.end'))
  const canNew = computed(() => caps.streamer())

  const connection = computed(() => {
    switch (store.connection) {
      case 'open':
        return { status: 'active' as const, text: t('connection.live') }
      case 'connecting':
      case 'idle':
        return { status: 'idle' as const, text: t('connection.connecting') }
      case 'reconnecting':
        return { status: 'reconnecting' as const, text: t('connection.reconnecting') }
      default:
        return { status: 'error' as const, text: t('connection.offline') }
    }
  })

  const renaming = useCommand()
  /** Sends a new name; true when the auction has it. */
  async function rename(text: string): Promise<boolean> {
    if (renaming.busy.value) return false
    const name = text.trim()
    if (!name || name === meta.value?.name) return true
    return Boolean(await renaming.run('auction.rename', { name }))
  }

  const retyping = useCommand()
  const draftType = ref('')
  const typeOptions = computed(() => {
    const options = [
      ...BuiltinAuctionTypes.map((value) => ({
        value: value as string,
        label: t(`auctionTypes.${value}`),
      })),
      ...(props.customTypes ?? []).map((c) => ({ value: `${customPrefix}${c.id}`, label: c.name })),
    ]
    // Keep the current custom type selectable even if it was deleted from settings.
    const current = meta.value?.type
    if (current && !options.some((o) => o.value === current))
      options.push({ value: current, label: typeText.value })
    return options
  })
  /** The form starts at the type the auction has now. */
  function startType() {
    draftType.value = meta.value?.type ?? 'other'
  }
  async function applyType(): Promise<boolean> {
    const type = draftType.value
    const custom = props.customTypes?.find((c) => `${customPrefix}${c.id}` === type)
    const payload: { type: string; typeLabel?: string } = { type }
    if (type.startsWith(customPrefix))
      payload.typeLabel = custom?.name ?? (type === meta.value?.type ? meta.value.typeLabel : '')
    return Boolean(await retyping.run('auction.setType', payload))
  }

  return {
    meta,
    typeText,
    lotsText,
    bidsText,
    metaText,
    canRename,
    canRetype,
    canSpin,
    canEnd,
    canNew,
    connection,
    rename,
    renameBusy: renaming.busy,
    draftType,
    typeOptions,
    startType,
    applyType,
    typeBusy: retyping.busy,
  }
}
