import { ref } from 'vue'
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
  const busy = ref(false)

  async function run<T extends CommandType>(
    type: T,
    payload: CommandPayloads[T],
    options: SendOptions & { errors?: Record<string, string> } = {},
  ): Promise<CommandResult | undefined> {
    busy.value = true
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
      busy.value = false
    }
  }

  return { run, busy }
}
