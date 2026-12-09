/**
 * Undo of one action from the log (M4-05, m4-design §4.3 "Concurrency"): send `undo{seqs}`;
 * a `dependents{seqs}` answer opens the dialog with them; confirming sends the union; a new
 * `dependents` answer (someone acted meanwhile) opens it again with the new list, and from the
 * third round on the dialog suggests a rollback. `too_many_dependents` and `rolled_back` open
 * it with what to do instead. Other refusals are toasts (useCommand).
 */
import { computed, ref, shallowRef, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useToast } from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import { CodeDependents } from '@/shared/api/contract'
import {
  CodeRolledBack,
  CodeTooManyDependents,
  type LogEntry,
  type LogLot,
} from '@/shared/api/generated/dto'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useCommand } from '../useCommand'
import { fetchCommandGroup, fetchEntries } from './api'
import { unionSeqs } from './undo'

/** What the dialog shows. */
export type UndoAsk =
  | {
      kind: 'dependents'
      /** The action's own events. */
      action: number[]
      /** Every other event the undo takes back, so far. */
      dependents: number[]
      /** 1 for the first dependents answer, 2 after someone acted meanwhile, … */
      round: number
    }
  /** `seq`: the earliest target; roll back to before it instead. */
  | { kind: 'tooMany'; seq: number }
  /** `seq`: the rollback that already reverted the action; undo that instead. */
  | { kind: 'rolledBack'; seq: number }

/** From this round on the dialog suggests a rollback ("after two rounds"). */
export const suggestRollbackFrom = 3

export function useLogUndo(auctionId: Ref<string | undefined>, known: () => readonly LogEntry[]) {
  const { t } = useI18n()
  const toast = useToast()
  const { run, busy: commandBusy } = useCommand()

  const open = ref(false)
  const ask = shallowRef<UndoAsk | null>(null)
  const resolving = ref(false)
  const busy = computed(() => commandBusy.value || resolving.value)
  /** Entries fetched for dependents the loaded list does not hold, and their names. */
  const fetched = shallowRef<Map<number, LogEntry>>(new Map())
  const people = shallowRef<Record<string, string>>({})
  const lots = shallowRef<Record<string, LogLot>>({})
  const loadingEntries = ref(false)
  let gen = 0

  /** The dependents' entries (oldest first); a seq not found stays a number. */
  const dependentEntries = computed<(LogEntry | number)[]>(() => {
    const a = ask.value
    if (a?.kind !== 'dependents') return []
    const bySeq = new Map(known().map((e) => [e.seq, e]))
    return a.dependents.map((seq) => bySeq.get(seq) ?? fetched.value.get(seq) ?? seq)
  })

  async function loadMissing(seqs: number[]) {
    const id = auctionId.value
    const have = new Set(known().map((e) => e.seq))
    const missing = seqs.filter((s) => !have.has(s) && !fetched.value.has(s))
    if (!id || missing.length === 0) return
    const mine = ++gen
    loadingEntries.value = true
    try {
      const found = await fetchEntries(id, missing)
      if (mine !== gen) return
      const next = new Map(fetched.value)
      for (const e of found.entries) next.set(e.seq, e)
      fetched.value = next
      people.value = { ...people.value, ...found.people }
      lots.value = { ...lots.value, ...found.lots }
    } catch {
      // The dialog shows the seqs it could not describe.
    } finally {
      if (mine === gen) loadingEntries.value = false
    }
  }

  async function send(action: number[], seqs: number[]) {
    let failure: unknown
    const result = await run(
      'undo',
      { seqs },
      {
        quiet: [CodeDependents, CodeTooManyDependents, CodeRolledBack],
        onError: (error) => {
          failure = error
        },
      },
    )
    if (result) {
      close()
      toast.show({ message: t('log.undo.done'), tone: 'success' })
      return
    }
    if (isApiError(failure, CodeDependents) && failure.seqs?.length) {
      const prev = ask.value?.kind === 'dependents' ? ask.value.round : 0
      const actionSet = new Set(action)
      const dependents = unionSeqs(
        seqs.filter((s) => !actionSet.has(s)),
        failure.seqs,
      )
      ask.value = { kind: 'dependents', action, dependents, round: prev + 1 }
      open.value = true
      void loadMissing(dependents)
      return
    }
    if (isApiError(failure, CodeTooManyDependents)) {
      ask.value = { kind: 'tooMany', seq: failure.seq ?? Math.min(...seqs) }
      open.value = true
      return
    }
    if (isApiError(failure, CodeRolledBack) && failure.seq) {
      ask.value = { kind: 'rolledBack', seq: failure.seq }
      open.value = true
      return
    }
    // Anything else was a toast already; the dialog has nothing more to ask.
    close()
  }

  /** "Undo" on a log entry: the seqs of that action (`undoTargets`). */
  function start(action: number[]) {
    if (action.length === 0 || busy.value) return
    ask.value = null
    void send(action, action)
  }

  /**
   * "Undo" on a group that may be incomplete (filtered log or split across a page boundary):
   * loads the complete `cmdSeq` group from the unfiltered log before computing targets and
   * checking permissions.
   */
  async function startGroup(
    cmdSeq: number,
    maxSeq: number,
    select: (entries: LogEntry[]) => number[],
  ) {
    const id = auctionId.value
    if (!id || busy.value) return
    resolving.value = true
    let targets: number[]
    try {
      const full = await fetchCommandGroup(id, cmdSeq, maxSeq)
      if (auctionId.value !== id) return
      targets = select(full)
    } catch (error) {
      toast.show({
        message: `${t('log.failed')} ${apiErrorMessage(error, t)}`,
        tone: 'danger',
      })
      return
    } finally {
      resolving.value = false
    }
    if (targets.length === 0) return
    ask.value = null
    void send(targets, targets)
  }

  /** Confirms the dialog: the action and every dependent shown. */
  function confirm() {
    const a = ask.value
    if (a?.kind !== 'dependents' || busy.value || loadingEntries.value) return
    void send(a.action, unionSeqs(a.action, a.dependents))
  }

  function close() {
    open.value = false
    ask.value = null
    gen++
    loadingEntries.value = false
  }

  return {
    open,
    ask,
    busy,
    dependentEntries,
    people,
    lots,
    loadingEntries,
    start,
    startGroup,
    confirm,
    close,
  }
}
