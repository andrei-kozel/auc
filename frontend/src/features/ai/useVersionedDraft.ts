import { computed, ref, shallowRef, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useToast } from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import { CodeConflict } from '@/shared/api/generated/dto'
import { useFormat } from '@/shared/i18n/format'
import { commandErrorMessage } from '@/features/auction/commandErrors'

interface Options<T> {
  load: () => Promise<T>
  save: (draft: T) => Promise<T>
  /** What a save would send, for "is anything changed". */
  shape: (draft: T) => unknown
  /** "Keep my changes": the newer version plus what this draft changed since `base`. */
  merge?: (base: T, mine: T, theirs: T) => T
  /** The toast after a save. */
  saved: () => string
}

/**
 * A draft of something saved with a version, as the settings page does it (M1-11): an error
 * keeps every edit, and a 409 loads the newer version and lets the person choose between it and
 * their edits.
 */
export function useVersionedDraft<T extends { version: number }>(options: Options<T>) {
  const { t } = useI18n()
  const fmt = useFormat()
  const toast = useToast()

  const status = ref<'loading' | 'ready' | 'error'>('loading')
  const saving = ref(false)
  /** The stored version the draft was started from. */
  const base = shallowRef<T | null>(null)
  /** A newer stored version, while the person chooses between it and their edits. */
  const theirs = shallowRef<T | null>(null)
  const draft = ref(null) as Ref<T | null>

  const copy = (value: T) => JSON.parse(JSON.stringify(value)) as T
  const same = (a: T, b: T) => JSON.stringify(options.shape(a)) === JSON.stringify(options.shape(b))
  const dirty = computed(() => !!draft.value && !!base.value && !same(draft.value, base.value))

  function take(value: T) {
    base.value = value
    draft.value = copy(value)
    theirs.value = null
  }

  async function load() {
    status.value = 'loading'
    try {
      take(await options.load())
      status.value = 'ready'
    } catch {
      status.value = 'error'
    }
  }

  async function onConflict() {
    let newer: T
    try {
      newer = await options.load()
    } catch (error) {
      // The edits stay; the next save conflicts again and tries to load once more.
      toast.show({ message: commandErrorMessage(error, t, undefined, fmt.num), tone: 'danger' })
      return
    }
    if (draft.value && same(draft.value, newer)) take(newer)
    else theirs.value = newer
    toast.show({ message: t('settings.conflictKept'), tone: 'danger', duration: 10000 })
  }

  async function save(): Promise<void> {
    if (!draft.value || !base.value || saving.value) return
    // Nothing to save (Enter in a field), or first the choice between two versions.
    if (!dirty.value || theirs.value) return
    const sent = copy({ ...draft.value, version: base.value.version })
    saving.value = true
    try {
      const stored = await options.save(sent)
      // Edited again while the save was out: those edits stay, on top of what is stored now.
      if (draft.value && !same(draft.value, sent)) {
        base.value = stored
        theirs.value = null
      } else take(stored)
      toast.show({ message: options.saved(), tone: 'success' })
    } catch (error) {
      if (isApiError(error, CodeConflict)) await onConflict()
      else
        toast.show({ message: commandErrorMessage(error, t, undefined, fmt.num), tone: 'danger' })
    } finally {
      saving.value = false
    }
  }

  function discard() {
    if (base.value) take(base.value)
  }

  function useTheirs() {
    if (theirs.value) take(theirs.value)
  }

  function keepMine() {
    if (!theirs.value || !draft.value || !base.value) return
    const newer = theirs.value
    if (options.merge) draft.value = options.merge(base.value, copy(draft.value), copy(newer))
    base.value = newer
    theirs.value = null
  }

  const remoteChanged = computed(() => theirs.value !== null)
  return { status, saving, draft, dirty, remoteChanged, load, save, discard, useTheirs, keepMine }
}
