/**
 * Removals that may take channel-point bids out of the auction (M3-05, m3-design §2.2, §8):
 * delete a queued bid, remove a bid from a lot, delete a lot, clear all, load/import replacing
 * the table. With paid bids affected the shared PaidBidsDialog asks first and the command goes
 * out with `paidBids`; without, the command is sent as before (undoable, as in M1).
 */
import { defineStore } from 'pinia'
import { shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { useToast } from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import { CodeConflict, CodeForbidden } from '@/shared/api/generated/dto'
import {
  CodePaidChoiceRequired,
  type CommandPayloads,
  type CommandResult,
  type PaidChoice,
} from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import type { SendOptions } from './commands'
import { affectedPaid, type RemovalTarget } from './paidBids'
import { useAuctionStore } from './store'
import type { useCommand } from './useCommand'

/** What the PaidBidsDialog shows. The affected set itself is recomputed live from the state. */
export interface PaidPrompt {
  target: RemovalTarget
  /** Name of the lot being deleted (title of the dialog). */
  lotName?: string
  /** The server's count after `paid_choice_required` (the auction changed meanwhile). */
  serverCount?: number
  canRefund: boolean
}

/** The one open question of the board: which choice for the paid bids of a removal. */
export const usePaidPromptStore = defineStore('paidPrompt', () => {
  const prompt = shallowRef<PaidPrompt | null>(null)
  let resolve: ((choice: PaidChoice | null) => void) | null = null

  /** Opens the dialog; resolves with the choice, or null when cancelled. */
  function ask(next: PaidPrompt): Promise<PaidChoice | null> {
    // A question still open (cannot normally happen: the dialog is modal) counts as cancelled.
    resolve?.(null)
    prompt.value = next
    return new Promise((done) => {
      resolve = done
    })
  }

  function answer(choice: PaidChoice | null): void {
    const done = resolve
    resolve = null
    prompt.value = null
    done?.(choice)
  }

  return { prompt, ask, answer }
})

/** The commands that can remove paid bids. */
export type RemovalType =
  'queue.delete' | 'bid.remove' | 'lot.delete' | 'lots.clear' | 'lots.replace'

export type RemovalOutcome =
  | {
      status: 'done'
      result: CommandResult
      /** Set when paid bids went with the command (then it can't be undone). */
      choice?: PaidChoice
      count: number
      /** "Points refunded for 3 bids." and the like, for a combined toast. */
      paidText?: string
      /**
       * The "See result" action for a refund toast (spread into `toast.show`): a refund is a
       * request to Twitch, its outcome shows on /redemptions (QA-8, review L30).
       */
      toastAction?: { actionLabel: string; onAction: () => void }
    }
  | { status: 'cancelled' }
  | { status: 'failed' }

type RunOptions = SendOptions & {
  errors?: Record<string, string>
  onError?: (error: unknown) => void
  /** Name of the lot (lot delete), for the dialog title. */
  lotName?: string
  /** Toast what happened to the paid bids (default); off when the caller toasts `paidText`. */
  announce?: boolean
  /**
   * Runs before the paid-bids dialog opens, e.g. to close the menu the removal started from so
   * the dialog does not open behind it (review L31).
   */
  beforeAsk?: () => void | Promise<void>
}

/**
 * Wraps a control's `useCommand()` (its `busy` keeps working): `remove(type, payload, target)`
 * asks about paid bids when the client's state has any, sends, and on `paid_choice_required`
 * (a paid bid arrived meanwhile) asks again with the server's count.
 */
export function usePaidRemoval(command: ReturnType<typeof useCommand>) {
  const store = useAuctionStore()
  const prompts = usePaidPromptStore()
  const toast = useToast()
  const { t } = useI18n()
  const fmt = useFormat()
  const router = useRouter()

  async function remove<T extends RemovalType>(
    type: T,
    payload: CommandPayloads[T],
    target: RemovalTarget,
    options: RunOptions = {},
  ): Promise<RemovalOutcome> {
    const { lotName, announce = true, beforeAsk, ...runOptions } = options
    const ask = async (serverCount?: number) => {
      await beforeAsk?.()
      return prompts.ask({
        target,
        canRefund: store.canRefund,
        ...(lotName !== undefined ? { lotName } : {}),
        ...(serverCount !== undefined ? { serverCount } : {}),
      })
    }

    let choice: PaidChoice | undefined
    let count = affectedPaid(store.live, target).count
    if (count > 0) {
      const picked = await ask()
      if (!picked) return { status: 'cancelled' }
      choice = picked
      // The state may have moved while the dialog was open: count what goes now.
      count = affectedPaid(store.live, target).count
    }

    // At most twice: a refusal can only come for a command sent without a choice.
    for (let attempt = 0; attempt < 2; attempt++) {
      let required: number | undefined
      const body = (choice ? { ...payload, paidBids: choice } : payload) as CommandPayloads[T]
      const result = await command.run(type, body, {
        ...runOptions,
        errors: {
          ...runOptions.errors,
          ...(choice ? { [CodeConflict]: t('paidBids.negative') } : {}),
          ...(choice === 'refund' ? { [CodeForbidden]: t('paidBids.forbidden') } : {}),
        },
        quiet: [CodePaidChoiceRequired],
        onError: (error) => {
          if (isApiError(error, CodePaidChoiceRequired)) required = error.count ?? 1
          runOptions.onError?.(error)
        },
      })
      if (required === undefined) {
        if (!result) return { status: 'failed' }
        if (!choice) return { status: 'done', result, count: 0 }
        const key = choice === 'refund' ? 'paidBids.refunded' : 'paidBids.accepted'
        const paidText = count > 0 ? t(key, { n: fmt.num(count) }, count) : undefined
        // A refund is a request to Twitch (it may already have been settled there, QA-8): the
        // toast says so and links to where the outcome shows.
        const toastAction =
          choice === 'refund' && paidText
            ? {
                actionLabel: t('paidBids.refundedAction'),
                onAction: () => void router.push('/redemptions?tab=recent'),
              }
            : undefined
        if (announce && paidText) toast.show({ message: paidText, tone: 'success', ...toastAction })
        return {
          status: 'done',
          result,
          choice,
          count,
          ...(paidText ? { paidText } : {}),
          ...(toastAction ? { toastAction } : {}),
        }
      }
      const picked = await ask(required)
      if (!picked) return { status: 'cancelled' }
      choice = picked
      count = Math.max(required, affectedPaid(store.live, target).count)
    }
    return { status: 'failed' }
  }

  return { remove, busy: command.busy }
}
