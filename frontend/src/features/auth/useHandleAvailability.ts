import { onScopeDispose, shallowRef, watch, type Ref } from 'vue'
import { api, ApiError, CodeNetwork } from '@/shared/api/http'
import type { HandleAvailability } from '@/shared/api/generated/dto'
import { localHandleProblem, type LocalHandleProblem } from './handle'

/** Server reasons (`handle_invalid`, `handle_reserved`, `handle_taken`) or a local rule. */
export type HandleReason = string | LocalHandleProblem

export type HandleCheck =
  /** Nothing to show (yet): no handle, or one too short to check, until the pause ends. */
  | { state: 'empty' }
  | { state: 'pending'; handle: string }
  | { state: 'available'; handle: string }
  | { state: 'unavailable'; handle: string; reason: HandleReason }
  | { state: 'error'; handle: string; error: ApiError }

export type HandleChecker = (handle: string, signal: AbortSignal) => Promise<HandleAvailability>

export const checkHandle: HandleChecker = (handle, signal) =>
  api.get<HandleAvailability>(`/api/v1/handles/${encodeURIComponent(handle)}`, { signal })

/**
 * Live availability of `handle`, checked `delayMs` after the user stops typing. Rules the
 * client can see (bad characters, too long) show at once; stale answers are discarded.
 */
export function useHandleAvailability(
  handle: Ref<string>,
  options: { delayMs?: number; check?: HandleChecker } = {},
) {
  const delayMs = options.delayMs ?? 300
  const check = options.check ?? checkHandle
  const result = shallowRef<HandleCheck>({ state: 'empty' })
  let timer: ReturnType<typeof setTimeout> | undefined
  let controller: AbortController | undefined

  function cancel(): void {
    if (timer !== undefined) clearTimeout(timer)
    timer = undefined
    controller?.abort()
    controller = undefined
  }

  async function run(value: string): Promise<void> {
    timer = undefined
    const problem = localHandleProblem(value)
    if (problem) {
      result.value = { state: 'unavailable', handle: value, reason: problem }
      return
    }
    const current = new AbortController()
    controller = current
    try {
      const answer = await check(value, current.signal)
      if (current.signal.aborted || handle.value !== value) return
      result.value = answer.available
        ? { state: 'available', handle: value }
        : { state: 'unavailable', handle: value, reason: answer.reason ?? 'handle_invalid' }
    } catch (error) {
      if (current.signal.aborted || handle.value !== value) return
      result.value = {
        state: 'error',
        handle: value,
        error: error instanceof ApiError ? error : new ApiError(0, CodeNetwork, String(error)),
      }
    } finally {
      if (controller === current) controller = undefined
    }
  }

  watch(
    handle,
    (value) => {
      cancel()
      if (value === '') {
        result.value = { state: 'empty' }
        return
      }
      const problem = localHandleProblem(value)
      if (problem && problem !== 'tooShort') {
        result.value = { state: 'unavailable', handle: value, reason: problem }
        return
      }
      // Too short: no request runs, so do not say "Checking…"; the reason shows after the pause.
      result.value = problem ? { state: 'empty' } : { state: 'pending', handle: value }
      timer = setTimeout(() => void run(value), delayMs)
    },
    { immediate: true },
  )

  onScopeDispose(cancel)

  /** Records what the server said on submit (e.g. someone took the handle meanwhile). */
  function markUnavailable(value: string, reason: HandleReason): void {
    cancel()
    result.value = { state: 'unavailable', handle: value, reason }
  }

  return { result, markUnavailable }
}
