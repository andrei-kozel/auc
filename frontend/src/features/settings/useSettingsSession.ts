import { watch } from 'vue'
import { useAuthStore } from '@/features/auth/store'
import { useSettingsStore } from './store'

/**
 * App-wide (App.vue): the settings belong to the signed-in account, so they are forgotten when
 * it signs out or its session ends (M3 review M17). The next account loads its own.
 */
export function useSettingsSession(): void {
  const auth = useAuthStore()
  const settings = useSettingsStore()
  watch(
    () => auth.isAuthenticated,
    (signedIn, was) => {
      if (was && !signedIn) settings.reset()
    },
  )
}
