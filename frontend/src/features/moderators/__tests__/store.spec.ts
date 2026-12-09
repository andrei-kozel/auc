import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { Invite, InviteCreated, ModeratorList } from '@/shared/api/contract'
import * as moderatorsApi from '../api'
import { useModeratorsStore } from '../store'
import { deferred } from '@/__tests__/fetchMock'

vi.mock('../api')

const api = vi.mocked(moderatorsApi)

const invite = (over: Partial<Invite> = {}): Invite => ({
  id: 'inv-1',
  preset: 'helper',
  permissions: ['placeBids'],
  createdAt: '2026-12-09T10:00:00Z',
  expiresAt: '2026-12-16T10:00:00Z',
  state: 'open',
  ...over,
})

const list: ModeratorList = {
  items: [
    {
      id: 'g1',
      name: 'Mod',
      status: 'active',
      source: 'invite',
      preset: 'helper',
      permissions: ['placeBids'],
      version: 1,
    },
  ],
  invites: [invite(), invite({ id: 'inv-2', state: 'used' })],
  limit: 5,
}

beforeEach(() => {
  vi.resetAllMocks()
  setActivePinia(createPinia())
})

describe('moderators store (M4-01)', () => {
  it('load fills items, invites and limit', async () => {
    api.listModerators.mockResolvedValue(list)
    const store = useModeratorsStore()
    expect(store.status).toBe('idle')
    await store.load()
    expect(store.status).toBe('ready')
    expect(store.items).toEqual(list.items)
    expect(store.invites).toEqual(list.invites)
    expect(store.limit).toBe(5)
    expect(store.openInvites.map((i) => i.id)).toEqual(['inv-1'])
  })

  it('a failed load sets status error', async () => {
    api.listModerators.mockRejectedValue(new Error('boom'))
    const store = useModeratorsStore()
    await store.load().catch(() => {})
    expect(store.status).toBe('error')
  })

  it('create returns the URL and keeps no token in the state', async () => {
    api.listModerators.mockResolvedValue(list)
    const created: InviteCreated = {
      invite: invite({ id: 'inv-3' }),
      url: 'https://x.test/invite#t=secret',
    }
    api.createInvite.mockResolvedValue(created)
    const store = useModeratorsStore()
    await store.load()
    const result = await store.create('helper')
    expect(api.createInvite).toHaveBeenCalledWith({ preset: 'helper', permissions: [] })
    expect(result.url).toBe('https://x.test/invite#t=secret')
    expect(store.invites[0]?.id).toBe('inv-3')
    expect(JSON.stringify(store.$state)).not.toContain('#t=')
  })

  it('revoke marks the invite revoked', async () => {
    api.listModerators.mockResolvedValue(list)
    api.revokeInvite.mockResolvedValue()
    const store = useModeratorsStore()
    await store.load()
    await store.revoke('inv-1')
    expect(api.revokeInvite).toHaveBeenCalledWith('inv-1')
    expect(store.invites.find((i) => i.id === 'inv-1')?.state).toBe('revoked')
    expect(store.openInvites).toEqual([])
  })

  it('update sends version, preset and permissions and replaces the row', async () => {
    api.listModerators.mockResolvedValue(list)
    const updated = { ...list.items[0]!, preset: 'custom', permissions: ['refunds'], version: 2 }
    api.updateModerator.mockResolvedValue(updated)
    const store = useModeratorsStore()
    await store.load()
    const result = await store.update('g1', 1, 'custom', ['refunds'])
    expect(api.updateModerator).toHaveBeenCalledWith('g1', {
      version: 1,
      preset: 'custom',
      permissions: ['refunds'],
    })
    expect(result).toEqual(updated)
    expect(store.items).toEqual([updated])
  })

  it('update leaves the row alone when the call fails', async () => {
    api.listModerators.mockResolvedValue(list)
    api.updateModerator.mockRejectedValue(new Error('boom'))
    const store = useModeratorsStore()
    await store.load()
    await expect(store.update('g1', 1, 'custom', [])).rejects.toThrow('boom')
    expect(store.items).toEqual(list.items)
  })

  it('remove drops the row after the server confirms', async () => {
    api.listModerators.mockResolvedValue(list)
    api.removeModerator.mockResolvedValue()
    const store = useModeratorsStore()
    await store.load()
    await store.remove('g1')
    expect(api.removeModerator).toHaveBeenCalledWith('g1')
    expect(store.items).toEqual([])
  })

  it('a load during a load queues one fetch after it, and older answers never win', async () => {
    const first = deferred<ModeratorList>()
    const second = deferred<ModeratorList>()
    api.listModerators.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    const store = useModeratorsStore()
    const a = store.load()
    const b = store.load()
    const c = store.load() // joins the queued fetch
    expect(api.listModerators).toHaveBeenCalledTimes(1)
    first.resolve({ ...list, items: [] })
    await a
    expect(store.items).toEqual([])
    second.resolve(list)
    await Promise.all([b, c])
    expect(api.listModerators).toHaveBeenCalledTimes(2)
    expect(store.items).toEqual(list.items)
  })

  it('a failed load still runs the queued one', async () => {
    const first = deferred<ModeratorList>()
    api.listModerators.mockReturnValueOnce(first.promise).mockResolvedValueOnce(list)
    const store = useModeratorsStore()
    const a = store.load()
    const b = store.load()
    first.reject(new Error('boom'))
    await expect(a).rejects.toThrow('boom')
    await b
    expect(store.status).toBe('ready')
    expect(store.items).toEqual(list.items)
  })
})
