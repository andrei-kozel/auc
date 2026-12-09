import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import type { Me } from '@/shared/api/generated/dto'
import { useAuthStore } from '../store'

const listeners = vi.hoisted(() => new Set<() => void>())
const userIds = vi.hoisted(() => [] as (string | undefined)[])

vi.mock('@/shared/api/ws', () => ({
  peekRealtimeClient: () => undefined,
  onRealtimeUnauthorized: (listener: () => void) => {
    listeners.add(listener)
    return () => listeners.delete(listener)
  },
  setRealtimeUserId: (id: string | undefined) => userIds.push(id),
}))

const me: Me = {
  user: { id: 'u1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic' },
}

beforeEach(() => {
  listeners.clear()
  userIds.length = 0
  setActivePinia(createPinia())
})

describe('auth store and the realtime client', () => {
  it('goes anonymous when the realtime connection finds the session ended', () => {
    const auth = useAuthStore()
    auth.$patch({ me, status: 'authenticated' })
    expect(listeners.size).toBe(1)
    for (const listener of listeners) listener()
    expect(auth.status).toBe('anonymous')
    expect(auth.me).toBeNull()
  })

  it('tells the realtime client who is signed in (M4: whose messages are the own)', async () => {
    const auth = useAuthStore()
    auth.$patch({ me, status: 'authenticated' })
    await nextTick()
    expect(userIds[userIds.length - 1]).toBe('u1')
    for (const listener of listeners) listener()
    await nextTick()
    expect(userIds[userIds.length - 1]).toBeUndefined()
  })

  it('stops listening when the store is disposed', () => {
    const auth = useAuthStore()
    expect(listeners.size).toBe(1)
    auth.$dispose()
    expect(listeners.size).toBe(0)
  })
})
