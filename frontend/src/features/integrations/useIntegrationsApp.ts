/**
 * App-level integration duties (M3 review M1, N6), run once from App.vue:
 *
 * - The Twitch connect round trip comes back to whatever page started it (Settings, or the
 *   reconnect banner on any page) with `?twitch=connected` or `?twitch_error=<code>`: show it once
 *   as a toast and take it out of the address.
 * - Logging out forgets the integration and the settle dialog of that account.
 */
import { watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { useToast } from '@/shared/ui'
import { useAuthStore } from '@/features/auth/store'
import { useSettleStore } from '@/features/redemptions/settle'
import { useIntegrationsStore } from './store'
import { twitchErrorText } from './status'

export function useIntegrationsApp(): void {
  const route = useRoute()
  const router = useRouter()
  const toast = useToast()
  const { t } = useI18n()
  const integrations = useIntegrationsStore()
  const settle = useSettleStore()
  const auth = useAuthStore()

  watch(
    () => [route.query.twitch, route.query.twitch_error] as const,
    ([ok, code]) => {
      if (ok === undefined && code === undefined) return
      if (ok === 'connected') {
        toast.show({ message: t('integrations.connectedToast'), tone: 'success' })
        void integrations.load().catch(() => {})
      } else if (typeof code === 'string') {
        toast.show({ message: twitchErrorText(code, t), tone: 'danger', duration: 12000 })
      }
      // Shown once: a reload or a shared link must not repeat it.
      const { twitch: _ok, twitch_error: _code, ...rest } = route.query
      void _ok
      void _code
      void router.replace({ path: route.path, query: rest, hash: route.hash })
    },
    { immediate: true },
  )

  watch(
    () => auth.isAuthenticated,
    (signedIn, was) => {
      if (was && !signedIn) {
        integrations.reset()
        settle.reset()
      }
    },
  )
}
