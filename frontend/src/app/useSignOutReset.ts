import { watch } from 'vue'
import { useAuthStore } from '@/features/auth/store'
import { useSettingsStore } from '@/features/settings/store'
import { useOwnWheelStore } from '@/features/wheel/store'
import { useModerationStore } from '@/features/moderation/store'

/**
 * App-wide (App.vue): state that belongs to the signed-in account is forgotten when it signs out
 * or its session ends (M3 review M17), so the next account in this tab neither sees it nor has
 * its own refused against it (settings versions only grow per account). The integrations and
 * settle stores are reset by `useIntegrationsApp`.
 */
export function useSignOutReset(): void {
  const auth = useAuthStore()
  const settings = useSettingsStore()
  const ownWheel = useOwnWheelStore()
  const moderation = useModerationStore()
  watch(
    () => auth.isAuthenticated,
    (signedIn, was) => {
      if (!was || signedIn) return
      settings.reset()
      ownWheel.reset()
      moderation.reset()
    },
  )
}
