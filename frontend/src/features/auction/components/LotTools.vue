<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AModal, useToast } from '@/shared/ui'
import { useAuctionStore } from '../store'
import { isApiError } from '@/shared/api/http'
import { CodeRateLimited } from '@/shared/api/generated/dto'
import { commandErrorMessage } from '../commandErrors'
import { useFormat } from '@/shared/i18n/format'
import { useCommand } from '../useCommand'
import { useCapabilities } from '../useCapabilities'
import { usePaidRemoval } from '../usePaidRemoval'
import { affectedPaid } from '../paidBids'
import { tableOf } from '../derive'
import { downloadText, lotsFileName, toLotsFile } from '../lotsFile'
import SavesDialog from './SavesDialog.vue'
import ImportLotsDialog from './ImportLotsDialog.vue'

/** Table tools (M1-10): saves, import, export and clear all with an undo toast. */
const props = defineProps<{ hideExport?: boolean }>()
const { t } = useI18n()
const toast = useToast()
const fmt = useFormat()
const store = useAuctionStore()
const clear = useCommand()
const removal = usePaidRemoval(clear)
const caps = useCapabilities()

// What this viewer may do (M4-03). Saves are the streamer's (§3.3); import offers what the viewer
// may do of append, replace and save-as; export is a read and stays for everyone.
const canSaves = computed(() => store.isLive && caps.streamer())
const canImport = computed(
  () =>
    store.isLive &&
    (caps.streamer() ||
      caps.canCommand('lots.replace', { replaceMode: 'append' }) ||
      mayRemove('lots.replace', 'replace', { replaceMode: 'replace' })),
)
const canClear = computed(() => store.isLive && mayRemove('lots.clear', 'clear'))
const canExport = computed(() => !props.hideExport)
const anyTool = computed(
  () => canSaves.value || canImport.value || canExport.value || canClear.value,
)

// The viewer lost the permission (an `access` message, M4-03) or the auction ended: close.
watch(canImport, (on) => {
  if (!on) importOpen.value = false
})
watch(canClear, (on) => {
  if (!on) clearOpen.value = false
})

/**
 * May the viewer send this removal? With channel-point bids in the table it also needs refunds;
 * the table is only scanned for them when that makes the difference.
 */
function mayRemove(
  type: 'lots.clear' | 'lots.replace',
  kind: 'clear' | 'replace',
  options: { replaceMode?: string } = {},
): boolean {
  if (caps.canCommand(type, { ...options, paid: true })) return true
  return caps.canCommand(type, options) && affectedPaid(store.live, { kind }).count === 0
}

const savesOpen = ref(false)
const importOpen = ref(false)
const clearOpen = ref(false)

// Another auction replaced the one these dialogs were opened for (ended here, a new one created
// in another tab): close them, so a confirm meant for the old table never reaches the new one.
watch(
  () => store.current?.id,
  (id, previous) => {
    if (previous === undefined || id === previous) return
    savesOpen.value = false
    importOpen.value = false
    clearOpen.value = false
  },
)

function exportTable() {
  const live = store.live
  if (!live) return
  const lots = tableOf(store.orderedLots)
  const file = toLotsFile({
    name: live.meta.name,
    auctionType: live.meta.type,
    typeLabel: live.meta.typeLabel,
    lots,
  })
  downloadText(lotsFileName(live.meta.name), JSON.stringify(file, null, 2))
  toast.show({
    message: t('tableTools.exported', { lots: fmt.count('lots', lots.length) }),
    tone: 'success',
  })
}

function seqRange(first: number, last: number): number[] {
  const seqs: number[] = []
  for (let seq = first; seq <= last; seq++) seqs.push(seq)
  return seqs
}

/** "Clear all": with channel-point bids in the lots the paid-bids dialog is the confirmation. */
function askClear() {
  if (affectedPaid(store.live, { kind: 'clear' }).count > 0) void clearAll()
  else clearOpen.value = true
}

async function clearAll() {
  // The seqs below belong to this auction: an Undo must never reach another one.
  const auctionId = store.current?.id
  const outcome = await removal.remove('lots.clear', {}, { kind: 'clear' }, { announce: false })
  if (outcome.status === 'cancelled') {
    clearOpen.value = false
    return
  }
  // A failure is shown by useCommand; keep the dialog so the user can retry or cancel.
  if (outcome.status !== 'done') return
  clearOpen.value = false
  if (outcome.choice) {
    // Paid bids went too: the clear can't be undone (m3-design §2.2), so no Undo is offered.
    const message = [t('tableTools.cleared'), outcome.paidText].filter(Boolean).join(' ')
    toast.show({ message, tone: 'success', ...outcome.toastAction })
    return
  }
  const { result } = outcome
  if (!auctionId || result.firstSeq === 0) return
  offerUndo(auctionId, seqRange(result.firstSeq, result.seq))
}

/** Countdown intervals still running (stopped when the board goes away). */
const countdowns = new Map<ReturnType<typeof setInterval>, number>()

onBeforeUnmount(() => {
  for (const [timer, toastId] of countdowns) {
    clearInterval(timer)
    toast.dismiss(toastId)
  }
  countdowns.clear()
})

/**
 * The clear-all toast with Undo. Undo is rate-limited per auction: on a 429 the offer stays
 * (QA BUG-02) as a countdown toast; Undo clicked during the wait is sent when it ends.
 */
function offerUndo(auctionId: string, seqs: number[]) {
  toast.show({
    message: t('tableTools.cleared'),
    actionLabel: t('tableTools.undo'),
    duration: 15000,
    onAction: () => void sendUndo(auctionId, seqs),
  })
}

async function sendUndo(auctionId: string, seqs: number[]) {
  // Another auction is open now (the cleared one ended): its seqs mean nothing there.
  if (store.current?.id !== auctionId) {
    toast.show({ message: t('tableTools.undoGone'), tone: 'danger' })
    return
  }
  try {
    await store.send('undo', { seqs })
    toast.show({ message: t('tableTools.undone'), tone: 'success' })
  } catch (error) {
    if (isApiError(error, CodeRateLimited)) {
      waitThenOfferUndo(auctionId, seqs, error.retryAfter ?? 3)
      return
    }
    toast.show({
      message: commandErrorMessage(error, t, store.live?.limits, fmt.num),
      tone: 'danger',
    })
  }
}

function waitThenOfferUndo(auctionId: string, seqs: number[], seconds: number) {
  let left = Math.max(1, Math.ceil(seconds))
  let requested = false
  let timer: ReturnType<typeof setInterval> | undefined
  const id = toast.show({
    message: t('tableTools.undoWait', { seconds: left }),
    actionLabel: t('tableTools.undo'),
    duration: 0,
    // Clicked during the wait: the region dismisses this toast; send when the wait is over.
    onAction: () => {
      requested = true
    },
  })
  const stop = () => {
    if (timer === undefined) return
    clearInterval(timer)
    countdowns.delete(timer)
    timer = undefined
  }
  timer = setInterval(() => {
    left -= 1
    if (left > 0) {
      if (!toast.update(id, { message: t('tableTools.undoWait', { seconds: left }) }) && !requested)
        stop()
      return
    }
    stop()
    if (requested) {
      void sendUndo(auctionId, seqs)
      return
    }
    // Ready again: the same toast offers Undo for its normal lifetime.
    toast.update(id, {
      message: t('tableTools.undoReady'),
      onAction: () => void sendUndo(auctionId, seqs),
      duration: 15000,
    })
  }, 1000)
  countdowns.set(timer, id)
}
</script>

<template>
  <div v-if="anyTool" class="tools" role="group" :aria-label="t('tableTools.label')">
    <!-- An ended board is read-only: no saves (load) or import; export stays. -->
    <AButton
      v-if="canSaves"
      variant="ghost"
      size="sm"
      icon-start="book"
      data-test="tools-saves"
      @click="savesOpen = true"
    >
      {{ t('tableTools.saves') }}
    </AButton>
    <AButton
      v-if="canImport"
      variant="ghost"
      size="sm"
      icon-start="plus"
      data-test="tools-import"
      @click="importOpen = true"
    >
      {{ t('tableTools.import') }}
    </AButton>
    <AButton
      v-if="canExport"
      variant="ghost"
      size="sm"
      icon-start="external-link"
      :disabled="store.lotCount === 0"
      data-test="tools-export"
      @click="exportTable"
    >
      {{ t('tableTools.export') }}
    </AButton>
    <AButton
      v-if="canClear"
      variant="ghost"
      size="sm"
      icon-start="trash"
      :disabled="store.lotCount === 0"
      data-test="tools-clear"
      @click="askClear"
    >
      {{ t('tableTools.clearAll') }}
    </AButton>

    <SavesDialog v-if="caps.streamer()" v-model:open="savesOpen" />
    <ImportLotsDialog v-model:open="importOpen" />
    <AModal
      v-model:open="clearOpen"
      :title="t('tableTools.clearTitle')"
      :description="t('tableTools.clearDescription')"
      :close-label="t('tableTools.close')"
      icon="trash"
      icon-tone="danger"
      :persistent="clear.busy.value"
    >
      <div class="tools__confirm">
        <AButton variant="ghost" :disabled="clear.busy.value" @click="clearOpen = false">{{
          t('tableTools.cancel')
        }}</AButton>
        <AButton
          variant="danger-solid"
          :loading="clear.busy.value"
          data-test="clear-confirm"
          @click="clearAll"
        >
          {{ t('tableTools.clearConfirm') }}
        </AButton>
      </div>
    </AModal>
  </div>
</template>

<style scoped>
.tools {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
}

.tools__confirm {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
}
</style>
