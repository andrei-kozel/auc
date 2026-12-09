/**
 * App-level result of "Import from Twitch" (M4-01), run once from App.vue: the backend redirects
 * back (Settings by default) with `?imported=&pending=&skipped=` (+ `limited=`, `truncated=1`,
 * `gone=`) or `?import_error=<code>`. `pending` are people who never logged in to auc; `limited`
 * are people who use auc whom the moderator limit blocked. Show it once as a toast, take it out of the address, and refresh the
 * moderators list if it was already loaded so the new rows appear.
 */
import { watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { useToast } from '@/shared/ui'
import { useModeratorsStore } from './store'

const knownErrors = new Set([
  'cancelled',
  'wrong_account',
  'missing_scopes',
  'twitch_unavailable',
  'expired',
  'failed',
  'rate_limited',
  'handle_required',
])

const keys = [
  'imported',
  'pending',
  'skipped',
  'limited',
  'truncated',
  'gone',
  'import_error',
] as const

function count(v: unknown): number {
  const n = typeof v === 'string' ? Number.parseInt(v, 10) : 0
  return Number.isFinite(n) && n > 0 ? n : 0
}

export function useImportResult(): void {
  const route = useRoute()
  const router = useRouter()
  const toast = useToast()
  const { t } = useI18n()
  const moderators = useModeratorsStore()

  watch(
    () => keys.map((k) => route.query[k]),
    () => {
      const q = route.query
      if (!keys.some((k) => q[k] !== undefined)) return

      if (q.import_error !== undefined) {
        const raw = Array.isArray(q.import_error) ? q.import_error[0] : q.import_error
        const code = raw && knownErrors.has(raw) ? raw : 'generic'
        toast.show({
          message: t(`moderators.import.errors.${code}`),
          tone: 'danger',
          duration: 12000,
        })
      } else {
        const imported = count(q.imported)
        const pending = count(q.pending)
        const skipped = count(q.skipped)
        const limited = count(q.limited)
        const gone = count(q.gone)
        const parts: string[] = []
        if (imported > 0) parts.push(t('moderators.import.added', { n: imported }, imported))
        if (pending > 0) parts.push(t('moderators.import.pending', { n: pending }, pending))
        if (skipped > 0) parts.push(t('moderators.import.skipped', { n: skipped }, skipped))
        const sentences: string[] = []
        if (parts.length > 0) sentences.push(`${parts.join(', ')}.`)
        if (limited > 0) sentences.push(t('moderators.import.limited', { n: limited }, limited))
        if (sentences.length === 0) sentences.push(t('moderators.import.none'))
        if (q.truncated === '1') sentences.push(t('moderators.import.truncated'))
        if (gone > 0) sentences.push(t('moderators.import.gone', { n: gone }, gone))
        toast.show({
          message: sentences.join(' '),
          // Success only when someone was added or will join; the rest is information.
          tone: imported + pending > 0 ? 'success' : 'neutral',
          duration: 12000,
        })
        if (moderators.status !== 'idle') void moderators.load().catch(() => {})
      }

      // Shown once: a reload or a shared link must not repeat it.
      const rest = { ...q }
      for (const k of keys) delete rest[k]
      void router.replace({ path: route.path, query: rest, hash: route.hash })
    },
    { immediate: true },
  )
}
