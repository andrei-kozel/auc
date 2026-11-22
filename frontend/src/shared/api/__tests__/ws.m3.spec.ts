import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  createRealtimeClient,
  emitIntegrations,
  emitRedemptions,
  onIntegrations,
  onRedemptions,
  type LiveServerMessage,
  type WebSocketLike,
} from '../ws'
import { lastOf } from '@/__tests__/fetchMock'

class FakeSocket implements WebSocketLike {
  onopen: ((event: Event) => void) | null = null
  onmessage: ((event: MessageEvent) => void) | null = null
  onclose: ((event: CloseEvent) => void) | null = null
  onerror: ((event: Event) => void) | null = null
  send(): void {}
  close(): void {}
  open(): void {
    this.onopen?.(new Event('open'))
  }
  receive(message: LiveServerMessage): void {
    this.onmessage?.(new MessageEvent('message', { data: JSON.stringify(message) }))
  }
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('M3 user messages (m3-design §7.3)', () => {
  it('passes `integrations` (with its version) and `redemptions` to the client callbacks', () => {
    const sockets: FakeSocket[] = []
    const integrations = vi.fn<(version: number) => void>()
    const redemptions = vi.fn<() => void>()
    const client = createRealtimeClient({
      url: 'ws://app.test/ws',
      createSocket: () => {
        const socket = new FakeSocket()
        sockets.push(socket)
        return socket
      },
      checkSession: async () => true,
      onIntegrations: integrations,
      onRedemptions: redemptions,
    })
    const release = client.hold()
    const socket = lastOf(sockets)
    if (!socket) throw new Error('no socket')
    socket.open()

    socket.receive({ type: 'integrations', version: 7 })
    socket.receive({ type: 'integrations' }) // no version: still a change, version 0
    socket.receive({ type: 'redemptions' })
    expect(integrations.mock.calls).toEqual([[7], [0]])
    expect(redemptions).toHaveBeenCalledTimes(1)
    release()
    client.close()
  })

  it('fans the messages out to every listener until it is removed', () => {
    const seen: string[] = []
    const stopA = onIntegrations((version) => seen.push(`i${version}`))
    const stopB = onRedemptions(() => seen.push('r'))
    emitIntegrations(3)
    emitRedemptions()
    stopA()
    stopB()
    emitIntegrations(4)
    emitRedemptions()
    expect(seen).toEqual(['i3', 'r'])
  })
})
