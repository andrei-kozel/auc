import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useToast } from '@/shared/ui'
import type { CommandPayloads, CommandResult, CommandType } from '@/shared/api/contract'
import { isApiError } from '@/shared/api/http'
import { useFormat } from '@/shared/i18n/format'
import type { SendOptions } from './commands'
import { commandErrorMessage } from './commandErrors'
import { useAuctionStore } from './store'

/**
 * Runs auction commands for one control: `busy` while in flight (spinner/disabled; no
 * optimistic UI), errors shown as a toast. Resolves the result, or undefined on failure.
 */
export function useCommand() {
  const store = useAuctionStore()
  const toast = useToast()
  const { t } = useI18n()
  const fmt = useFormat()
  /** Commands of this control still in flight (several may be: e.g. quick adds). */
  const pending = ref(0)
  const busy = computed(() => pending.value > 0)

  async function run<T extends CommandType>(
    type: T,
    payload: CommandPayloads[T],
    options: SendOptions & { errors?: Record<string, string> } = {},
  ): Promise<CommandResult | undefined> {
    pending.value += 1
    try {
      return await store.send(type, payload, options)
    } catch (error) {
      const specific = isApiError(error) ? options.errors?.[error.code] : undefined
      toast.show({
        message: specific ?? commandErrorMessage(error, t, store.live?.limits, fmt.num),
        tone: 'danger',
      })
      return undefined
    } finally {
      pending.value -= 1
    }
  }

  return { run, busy }
}
