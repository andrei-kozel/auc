import { defineStore } from 'pinia'
import { ref } from 'vue'
import { createReloader } from '@/shared/lib/reloader'
import { aiApi } from './api'

/**
 * Whether the operator offers AI checks (the feature switch `ai`). The switch is the same for
 * everyone, so a moderator reads it like the streamer. Not known yet = off: nothing about AI is
 * shown until the server says it may be. A failed read keeps the last answer.
 */
export const useAiAvailability = defineStore('aiAvailability', () => {
  const available = ref(false)
  const loader = createReloader(aiApi.status, (status) => {
    available.value = status.available
  })
  /** Asks again; calls in a burst cost one request. */
  return { available, refresh: () => loader.schedule() }
})
