/**
 * Rollback from the log (M4-06, m4-design §4.5, §8, PD-4): "Roll back to here" loads the
 * server's preview of `rollback{toSeq}`; confirming sends it with the preview's `seenSeq`. A
 * `conflict` (someone acted since the preview, or the auction moved on in a way the preview
 * did not cover) loads a new preview and says so; nothing is rolled back unseen. Other
 * refusals are toasts (useCommand).
 */
import { computed, ref, shallowRef, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useToast } from '@/shared/ui'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { isApiError } from '@/shared/api/http'
import { CodeConflict, type RollbackPreview } from '@/shared/api/generated/dto'
import { useCommand } from '../useCommand'
import { fetchCommandGroup, fetchRollbackPreview } from './api'

export function useLogRollback(auctionId: Ref<string | undefined>, currentSeq?: () => number) {
  const { t } = useI18n()
  const toast = useToast()
  const { run, busy: commandBusy } = useCommand()

  const open = ref(false)
  /** The seq rolled back to: the state right after it. */
  const toSeq = ref(0)
  const preview = shallowRef<RollbackPreview | null>(null)
  const loading = ref(false)
  const resolving = ref(false)
  const busy = computed(() => commandBusy.value || resolving.value)
  /** Why the preview could not be loaded, if it could not. */
  const error = shallowRef<unknown>(null)
  /** The preview shown replaces one that went out of date (a conflict on confirm). */
  const changed = ref(false)
  let gen = 0

  const canConfirm = computed(
    () => !!preview.value && !preview.value.blocked && !loading.value && !busy.value,
  )

  async function load() {
    const id = auctionId.value
    if (!id || toSeq.value < 1) return
    const mine = ++gen
    loading.value = true
    error.value = null
    try {
      const p = await fetchRollbackPreview(id, toSeq.value)
      if (mine === gen) preview.value = p
    } catch (e) {
      if (mine !== gen) return
      preview.value = null
      error.value = e
    } finally {
      if (mine === gen) loading.value = false
    }
  }

  /** "Roll back to here": the state right after event `seq`. */
  function start(seq: number) {
    if (seq < 1 || busy.value) return
    toSeq.value = seq
    preview.value = null
    changed.value = false
    open.value = true
    void load()
  }

  /**
   * "Roll back to here" on a group that may be incomplete (filtered log or split across a
   * page boundary): loads the complete `cmdSeq` group from the unfiltered log so `toSeq` is
   * always the command's last event, never a middle seq.
   */
  async function startGroup(cmdSeq: number, maxSeq: number) {
    const id = auctionId.value
    if (!id || busy.value) return
    resolving.value = true
    let resolved: number
    try {
      const full = await fetchCommandGroup(id, cmdSeq, maxSeq)
      if (auctionId.value !== id) return
      resolved = full.reduce((m, e) => Math.max(m, e.seq), maxSeq)
    } catch (e) {
      toast.show({
        message: `${t('log.failed')} ${apiErrorMessage(e, t)}`,
        tone: 'danger',
      })
      return
    } finally {
      resolving.value = false
    }
    const liveSeq = currentSeq?.() ?? 0
    if (liveSeq > 0 && resolved >= liveSeq) {
      toast.show({ message: t('rollback.nothing') })
      return
    }
    start(resolved)
  }

  async function confirm() {
    const p = preview.value
    if (!p || !canConfirm.value) return
    let failure: unknown
    const result = await run(
      'rollback',
      { toSeq: p.toSeq, seenSeq: p.seenSeq },
      {
        quiet: [CodeConflict],
        onError: (e) => {
          failure = e
        },
      },
    )
    if (result) {
      close()
      toast.show({ message: t('rollback.done', { seq: p.toSeq }), tone: 'success' })
      return
    }
    if (isApiError(failure, CodeConflict)) {
      changed.value = true
      await load()
    }
    // Anything else was a toast; the dialog stays so the user can retry or cancel.
  }

  function close() {
    open.value = false
    gen++
    preview.value = null
    error.value = null
    loading.value = false
    changed.value = false
  }

  return {
    open,
    toSeq,
    preview,
    loading,
    error,
    changed,
    busy,
    canConfirm,
    start,
    startGroup,
    confirm,
    close,
    retry: load,
  }
}
