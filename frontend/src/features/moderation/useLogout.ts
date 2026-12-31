import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { useToast } from '@/shared/ui'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useAuthStore } from '@/features/auth/store'

/** Logs out and goes to the login page; says why when it cannot. */
export function useLogout() {
  const { t } = useI18n()
  const auth = useAuthStore()
  const router = useRouter()
  const toast = useToast()
  const loggingOut = ref(false)

  async function logout() {
    if (loggingOut.value) return
    loggingOut.value = true
    try {
      await auth.logout()
      await router.push('/login')
    } catch (error) {
      toast.show({ message: apiErrorMessage(error, t), tone: 'danger' })
    } finally {
      loggingOut.value = false
    }
  }
  return { loggingOut, logout }
}
