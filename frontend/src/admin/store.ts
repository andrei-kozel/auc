import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

import type { AdminMe } from '@/shared/api/generated/dto'

import { adminApi, freshForS, isAdminApiError, relogin } from './api'

type State = 'loading' | 'ready' | 'signedOut' | 'error'

/** The signed-in admin (GET /admin/api/me) and the age of their login. */
export const useAdminStore = defineStore('admin', () => {
  const me = ref<AdminMe>()
  const state = ref<State>('loading')
  const loadedAt = ref(0)

  async function load() {
    state.value = 'loading'
    try {
      me.value = await adminApi.get<AdminMe>('/me')
      loadedAt.value = Date.now()
      state.value = 'ready'
    } catch (error) {
      me.value = undefined
      state.value = isAdminApiError(error) && error.status === 401 ? 'signedOut' : 'error'
    }
  }

  /** The login's age now, in seconds. */
  function sessionAge(now = Date.now()): number {
    if (!me.value) return Infinity
    return me.value.sessionAgeS + Math.floor((now - loadedAt.value) / 1000)
  }

  const name = computed(() => me.value?.name ?? '')

  /**
   * True when a destructive action may go ahead; otherwise sends the admin through the login
   * first (the server would answer reauth_required).
   */
  function ensureFresh(now = Date.now()): boolean {
    if (sessionAge(now) <= freshForS) return true
    relogin()
    return false
  }

  async function logout() {
    try {
      await adminApi.post('/auth/logout')
    } finally {
      me.value = undefined
      state.value = 'signedOut'
    }
  }

  return { me, state, loadedAt, name, load, sessionAge, ensureFresh, logout }
})
