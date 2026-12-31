/**
 * "Undo" in the message after something was deleted (clear all, one bid). The seqs belong to one
 * auction: an Undo never reaches another. Undo is rate-limited per auction: on a 429 the offer
 * stays (QA BUG-02) as a countdown; Undo clicked during the wait is sent when it ends. Nothing here
 * belongs to a component: the bid card that offered it is gone by then.
 */
import { useI18n } from 'vue-i18n'
import { useToast } from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import { CodeRateLimited, type CommandResult } from '@/shared/api/generated/dto'
import { useFormat } from '@/shared/i18n/format'
import { commandErrorMessage } from './commandErrors'
import { useAuctionStore } from './store'

export interface UndoTexts {
  /** What was deleted, next to "Undo". */
  message: string
  undone: string
  /** The wait after a 429 is over. */
  ready: string
  /** The board shows another auction now. */
  gone: string
}

export function useUndoOffer() {
  const { t } = useI18n()
  const fmt = useFormat()
  const toast = useToast()
  const store = useAuctionStore()

  /** Offers to undo every event of `result`, a command sent to the auction `auctionId`. */
  function offer(auctionId: string | undefined, result: CommandResult, texts: UndoTexts): void {
    if (!auctionId || result.firstSeq === 0) return
    const seqs: number[] = []
    for (let seq = result.firstSeq; seq <= result.seq; seq++) seqs.push(seq)
    toast.show({
      message: texts.message,
      actionLabel: t('tableTools.undo'),
      duration: 15000,
      onAction: () => void send(auctionId, seqs, texts),
    })
  }

  async function send(auctionId: string, seqs: number[], texts: UndoTexts) {
    if (store.current?.id !== auctionId) {
      toast.show({ message: texts.gone, tone: 'danger' })
      return
    }
    try {
      await store.send('undo', { seqs })
      toast.show({ message: texts.undone, tone: 'success' })
    } catch (error) {
      if (isApiError(error, CodeRateLimited)) {
        wait(auctionId, seqs, texts, error.retryAfter ?? 3)
        return
      }
      toast.show({
        message: commandErrorMessage(error, t, store.live?.limits, fmt.num),
        tone: 'danger',
      })
    }
  }

  function wait(auctionId: string, seqs: number[], texts: UndoTexts, seconds: number) {
    let left = Math.max(1, Math.ceil(seconds))
    let requested = false
    const id = toast.show({
      message: t('tableTools.undoWait', { seconds: left }),
      actionLabel: t('tableTools.undo'),
      duration: 0,
      // Clicked during the wait: the region dismisses this toast; send when the wait is over.
      onAction: () => {
        requested = true
      },
    })
    const timer = setInterval(() => {
      // The board went away, or shows another auction: nothing to undo there.
      if (store.current?.id !== auctionId) {
        clearInterval(timer)
        toast.dismiss(id)
        return
      }
      left -= 1
      if (left > 0) {
        const shown = toast.update(id, { message: t('tableTools.undoWait', { seconds: left }) })
        if (!shown && !requested) clearInterval(timer)
        return
      }
      clearInterval(timer)
      if (requested) {
        void send(auctionId, seqs, texts)
        return
      }
      // Ready again: the same toast offers Undo for its normal lifetime.
      toast.update(id, {
        message: texts.ready,
        onAction: () => void send(auctionId, seqs, texts),
        duration: 15000,
      })
    }, 1000)
  }

  return { offer }
}
