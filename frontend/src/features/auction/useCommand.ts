import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useToast } from '@/shared/ui'
import type { CommandPayloads, CommandResult, CommandType } from '@/shared/api/contract'
import { isApiError, isUnauthorized } from '@/shared/api/http'
import { useFormat } from '@/shared/i18n/format'
import type { SendOptions } from './commands'
import { commandErrorMessage } from './commandErrors'
import { useAuctionStore } from './store'
import { useAuthStore } from '@/features/auth/store'
import { useRoute } from 'vue-router'

/**
 * Runs auction commands for one control: `busy` while in flight (spinner/disabled; no
 * optimistic UI), errors shown as a toast. Resolves the result, or undefined on failure.
 */
export function useCommand() {
  const store = useAuctionStore()
  const toast = useToast()
  const { t } = useI18n()
  const fmt = useFormat()
  const auth = useAuthStore()
  const route = useRoute()
  /** Commands of this control still in flight (several may be: e.g. quick adds). */
  const pending = ref(0)
  const busy = computed(() => pending.value > 0)

  async function run<T extends CommandType>(
    type: T,
    payload: CommandPayloads[T],
    options: SendOptions & {
      errors?: Record<string, string>
      /** Called with the error before the toast (e.g. to update the dialog). */
      onError?: (error: unknown) => void
      /** Error codes the caller handles itself: no toast (e.g. paid_choice_required). */
      quiet?: readonly string[]
    } = {},
  ): Promise<CommandResult | undefined> {
    pending.value += 1
    let retrying: number | undefined
    try {
      return await store.send(type, payload, {
        ...options,
        onRetry: (error, attempt) => {
          options.onRetry?.(error, attempt)
          // One quiet notice while the same command is retried (same clientCmdId).
          retrying ??= toast.show({ message: t('commandErrors.retrying'), duration: 0 })
        },
      })
    } catch (error) {
      // The caller gave up on this command (its signal aborted): nothing to tell the user.
      if (options.signal?.aborted || (error instanceof DOMException && error.name === 'AbortError'))
        return undefined
      options.onError?.(error)
      if (isApiError(error) && options.quiet?.includes(error.code)) return undefined
      const specific = isApiError(error) ? options.errors?.[error.code] : undefined
      const sessionEnded = isUnauthorized(error)
      toast.show({
        message: specific ?? commandErrorMessage(error, t, store.live?.limits, fmt.num),
        tone: 'danger',
        ...(sessionEnded
          ? {
              actionLabel: t('connection.login'),
              onAction: () => auth.login(route?.fullPath ?? '/'),
            }
          : {}),
      })
      return undefined
    } finally {
      pending.value -= 1
      if (retrying !== undefined) toast.dismiss(retrying)
    }
  }

  return { run, busy }
}
