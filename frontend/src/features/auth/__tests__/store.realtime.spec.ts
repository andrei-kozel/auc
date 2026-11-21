import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { Me } from '@/shared/api/generated/dto'
import { useAuthStore } from '../store'

const listeners = vi.hoisted(() => new Set<() => void>())

vi.mock('@/shared/api/ws', () => ({
  peekRealtimeClient: () => undefined,
  onRealtimeUnauthorized: (listener: () => void) => {
    listeners.add(listener)
    return () => listeners.delete(listener)
  },
}))

const me: Me = {
  user: { id: 'u1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic' },
}

beforeEach(() => {
  listeners.clear()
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

  it('stops listening when the store is disposed', () => {
    const auth = useAuthStore()
    expect(listeners.size).toBe(1)
    auth.$dispose()
    expect(listeners.size).toBe(0)
  })
})
