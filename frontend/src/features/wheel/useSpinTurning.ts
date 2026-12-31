/**
 * Whether the wheel of the auction's latest spin still turns, for the views without a wheel (the
 * event log): the server's clock and the spin's own end decide, as on the wheel page
 * (`useSpinPlayback`), so every tab learns the result at the same moment, also after a refresh and
 * with reduced motion.
 */
import { computed, onScopeDispose, ref, watch, type Ref } from 'vue'
import type { Spin } from '@/shared/api/contract'
import { getRealtimeClient, onServerClockChange } from '@/shared/api/ws'
import { spinEndsAt } from './geometry'
import { useClockKnown } from './useClockKnown'

export function useSpinTurning(spin: Readonly<Ref<Spin | null>>) {
  const clockKnown = useClockKnown()
  /** The spin that has stopped: a new one turns from its first moment. */
  const stoppedId = ref<string>()
  let timer: ReturnType<typeof setTimeout> | undefined

  function check() {
    clearTimeout(timer)
    const current = spin.value
    if (!current) return
    const wait = spinEndsAt(current) - getRealtimeClient().serverNow()
    if (wait <= 0) {
      stoppedId.value = current.id
      return
    }
    // The clock was corrected: it turns after all.
    if (stoppedId.value === current.id) stoppedId.value = undefined
    timer = setTimeout(check, wait)
  }
  watch([() => spin.value?.id, () => spin.value?.startAtMs], check, { immediate: true })
  const stopClock = onServerClockChange(check)
  onScopeDispose(() => {
    clearTimeout(timer)
    stopClock()
  })

  return computed(() => !!spin.value && (!clockKnown.value || stoppedId.value !== spin.value.id))
}
