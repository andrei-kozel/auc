/**
 * Whether the server clock is known. The own list loads over HTTP, possibly before the socket's
 * `hello` corrects the clock: on a computer whose clock is ahead, a spin that is still turning
 * would look finished and show its result early. Without a `hello` the page goes on after a while.
 */
import { onScopeDispose, readonly, ref, watch } from 'vue'
import { getRealtimeClient, onServerClockChange } from '@/shared/api/ws'

/** `hello` is the first message of a socket: it follows the opening at once. */
export const HelloWaitMs = 500
/** Without a connection: the own list works on the computer's own clock. */
export const NoSocketWaitMs = 3000

export function useClockKnown() {
  const client = getRealtimeClient()
  const known = ref(client.status.value === 'open')
  let timer: ReturnType<typeof setTimeout> | undefined
  const settle = () => {
    clearTimeout(timer)
    known.value = true
  }
  const arm = (ms: number) => {
    clearTimeout(timer)
    timer = setTimeout(settle, ms)
  }
  if (!known.value) {
    arm(NoSocketWaitMs)
    const stop = watch(client.status, (status) => {
      if (status !== 'open') return
      stop()
      if (!known.value) arm(HelloWaitMs)
    })
  }
  const stopClock = onServerClockChange(settle)
  onScopeDispose(() => {
    clearTimeout(timer)
    stopClock()
  })
  return readonly(known)
}
