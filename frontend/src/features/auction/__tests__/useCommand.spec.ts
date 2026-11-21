import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json, mockApi } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import { useCommand } from '../useCommand'
import { useAuctionStore } from '../store'

afterEach(() => {
  vi.unstubAllGlobals()
  useToast().clearAll()
})

describe('useCommand', () => {
  it('stays quiet about a command its caller aborted (L37)', async () => {
    mockApi({
      'POST /api/v1/auctions/auc-1/commands': () =>
        Promise.reject(new DOMException('The operation was aborted.', 'AbortError')),
    })
    let command: ReturnType<typeof useCommand> | undefined
    const Probe = defineComponent(() => {
      command = useCommand()
      return () => h('div')
    })
    await mountView(Probe, '/')
    useAuctionStore().current = {
      id: 'auc-1',
      name: 'x',
      type: 'games',
      typeLabel: '',
      status: 'live',
      createdAt: '2026-11-21T19:00:00Z',
    }
    const controller = new AbortController()
    controller.abort()
    const result = await command!.run('timer.start', {}, { signal: controller.signal })
    await flushPromises()
    expect(result).toBeUndefined()
    expect(useToast().toasts).toHaveLength(0)
    expect(command!.busy.value).toBe(false)
  })

  it('still reports other failures', async () => {
    mockApi({
      'POST /api/v1/auctions/auc-1/commands': () => json(409, { code: 'ended', message: 'x' }),
    })
    let command: ReturnType<typeof useCommand> | undefined
    const Probe = defineComponent(() => {
      command = useCommand()
      return () => h('div')
    })
    await mountView(Probe, '/')
    useAuctionStore().current = {
      id: 'auc-1',
      name: 'x',
      type: 'games',
      typeLabel: '',
      status: 'live',
      createdAt: '2026-11-21T19:00:00Z',
    }
    await command!.run('timer.start', {})
    expect(useToast().toasts).toHaveLength(1)
  })
})
