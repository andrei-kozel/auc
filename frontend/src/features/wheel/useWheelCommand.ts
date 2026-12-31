/**
 * Commands of the auction wheel with verifiable random (M7-03, m7-wheels-design §4): the next
 * spin's seal is asked for as soon as it is missing, and a spin refused for the lack of one is
 * sent again after it.
 */
import { computed, watch, type Ref } from 'vue'
import { isApiError } from '@/shared/api/http'
import { CodeSealRequired, type CommandPayloads, type CommandResult } from '@/shared/api/contract'
import { useAuctionStore } from '@/features/auction/store'
import { useCommand } from '@/features/auction/useCommand'

/** Refused with a code the caller expects, so nobody was told. */
export interface Refused {
  refused: string
}
export type WheelOutcome = CommandResult | Refused | 'failed'

export function isRefused(outcome: unknown): outcome is Refused {
  return typeof outcome === 'object' && outcome !== null && 'refused' in outcome
}

export function useWheelCommand(verifiable: Readonly<Ref<boolean>>) {
  const auction = useAuctionStore()
  const command = useCommand()
  const sealing = useCommand()

  const sealMissing = computed(() => auction.phase === 'live' && verifiable.value && !auction.seal)
  /** The auction this page has already asked for a seal: a failure is not repeated for ever. */
  let askedFor: string | undefined
  watch(
    [sealMissing, () => auction.current?.id],
    ([missing, id]) => {
      if (!missing || !id || askedFor === id) return
      askedFor = id
      // Quiet: a spin asks again and then says what is wrong.
      void sealing.run('wheel.seal', {}, { errors: {}, quiet: [CodeSealRequired] })
    },
    { immediate: true },
  )

  async function once<T extends keyof CommandPayloads>(
    type: T,
    payload: CommandPayloads[T],
    quiet: readonly string[],
  ): Promise<{ outcome: WheelOutcome; code?: string }> {
    let code: string | undefined
    const result = await command.run(type, payload, {
      quiet,
      onError: (error) => (code = isApiError(error) ? error.code : undefined),
    })
    if (result) return { outcome: result }
    return { outcome: code && quiet.includes(code) ? { refused: code } : 'failed', code }
  }

  /** Sends a wheel command; error codes in `quiet` show no message. */
  async function send<T extends keyof CommandPayloads>(
    type: T,
    payload: CommandPayloads[T],
    quiet: readonly string[] = [],
  ): Promise<WheelOutcome> {
    const first = await once(type, payload, [...quiet, CodeSealRequired])
    if (first.code !== CodeSealRequired) return first.outcome
    if (!(await command.run('wheel.seal', {}))) return 'failed'
    return (await once(type, payload, quiet)).outcome
  }

  return { send, busy: command.busy }
}
