import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { ApiError } from '@/shared/api/http'
import type { Invite, ModeratorList } from '@/shared/api/contract'
import { mountView } from '@/__tests__/mountView'
import { deferred } from '@/__tests__/fetchMock'
import { emitModeratorsChanged, emitRealtimeOpen } from '@/shared/api/ws'
import * as moderatorsApi from '../api'
import { presetPermissions } from '../presets'
import ModeratorsSection from '../components/ModeratorsSection.vue'

vi.mock('../api')
const api = vi.mocked(moderatorsApi)

const inHours = (h: number) => new Date(Date.now() + h * 3_600_000).toISOString()
const invite = (id: string, state: string, preset = 'helper'): Invite => ({
  id,
  preset,
  permissions: [],
  createdAt: new Date().toISOString(),
  expiresAt: inHours(23),
  state,
})

const list: ModeratorList = {
  limit: 2,
  items: [
    {
      id: 'g1',
      userId: 'u1',
      name: 'Alice',
      status: 'active',
      source: 'invite',
      preset: 'moderator',
      permissions: [...presetPermissions.moderator],
      version: 1,
    },
    {
      id: 'g2',
      name: 'bob_tw',
      status: 'pending',
      source: 'twitch',
      preset: 'helper',
      permissions: [...presetPermissions.helper],
      version: 1,
      expiresAt: inHours(48),
    },
    {
      id: 'g3',
      name: 'carol_tw',
      status: 'pending',
      source: 'twitch',
      preset: 'helper',
      permissions: [...presetPermissions.helper],
      version: 1,
      blocked: 'limit',
    },
  ],
  invites: [
    invite('i1', 'open'),
    invite('i2', 'used'),
    invite('i3', 'revoked'),
    invite('i4', 'expired'),
    invite('i5', 'open', 'cohost'),
  ],
}

const url = 'https://auc.example/invite#t=SECRET'
let wrapper: VueWrapper
const body = () => document.body.textContent ?? ''
const q = <T extends HTMLElement>(sel: string) => document.querySelector<T>(sel)

async function open(data: ModeratorList | Error = list) {
  if (data instanceof Error) api.listModerators.mockRejectedValue(data)
  else api.listModerators.mockResolvedValue(structuredClone(data))
  const result = await mountView(ModeratorsSection, '/settings', { attach: true })
  wrapper = result.wrapper
  await flushPromises()
  return result
}

async function openDialog() {
  await wrapper.get('[data-test="invite-open"]').trigger('click')
  await flushPromises()
}

async function create() {
  q<HTMLButtonElement>('[data-test="invite-create"]')!.click()
  await flushPromises()
}

beforeEach(async () => {
  vi.resetAllMocks()
  // The start URL is pure: keep the real one under the automock.
  const actual = await vi.importActual<typeof import('../api')>('../api')
  api.moderatorImportUrl.mockImplementation(actual.moderatorImportUrl)
  useToast().clearAll()
  Object.defineProperty(navigator, 'clipboard', {
    value: { writeText: vi.fn<(text: string) => Promise<void>>().mockResolvedValue(undefined) },
    configurable: true,
  })
})
afterEach(() => {
  wrapper?.unmount()
  vi.unstubAllGlobals()
})

describe('ModeratorsSection', () => {
  it('lists moderators with preset and status, and pending rows with expiry or the plan limit', async () => {
    await open()
    const rows = wrapper.findAll('[data-test="moderator-row"]')
    expect(rows).toHaveLength(3)
    expect(rows[0]!.text()).toContain('Alice')
    expect(rows[0]!.text()).toContain('Moderator')
    expect(rows[1]!.text()).toContain('bob_tw')
    expect(rows[1]!.text()).toContain('Waiting for login')
    expect(rows[1]!.text()).toMatch(/in 2 days/)
    expect(rows[2]!.text()).toContain('Plan limit')
    expect(wrapper.text()).not.toContain('(changed)')
  })

  it('shows "Co-host (changed)" when the permissions differ from the picked preset', async () => {
    const cohost = {
      ...list.items[0]!,
      preset: 'cohost',
      permissions: presetPermissions.cohost.filter((p) => p !== 'timer'),
    }
    await open({ ...list, items: [cohost] })
    expect(wrapper.get('[data-test="moderator-row"]').text()).toContain('Co-host (changed)')
  })

  it('shows only open invites, with preset and relative expiry', async () => {
    await open()
    const rows = wrapper.findAll('[data-test="invite-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0]!.text()).toContain('Helper')
    expect(rows[0]!.text()).toMatch(/Expires in 23 hours/)
    expect(rows[1]!.text()).toContain('Co-host')
  })

  it('counts the open invites down and drops one that expires while the page is open', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] })
    try {
      const soon = {
        ...invite('i1', 'open'),
        expiresAt: new Date(Date.now() + 170_000).toISOString(),
      }
      await open({ ...list, invites: [soon] })
      const rows = () => wrapper.findAll('[data-test="invite-row"]').map((r) => r.text())
      expect(rows()[0]).toContain('Expires in 3 minutes')
      await vi.advanceTimersByTimeAsync(60_000)
      expect(rows()[0]).toContain('Expires in 2 minutes')
      await vi.advanceTimersByTimeAsync(120_000)
      expect(rows()).toEqual([])
      expect(wrapper.text()).toContain('No open invites.')
    } finally {
      vi.useRealTimers()
    }
  })

  it('creates an invite, shows the link and copies it', async () => {
    await open()
    api.createInvite.mockResolvedValue({ invite: invite('i9', 'open'), url })
    await openDialog()
    expect(q('[data-test="invite-url"]')).toBeNull()
    expect(api.createInvite).not.toHaveBeenCalled()
    await create()
    expect(api.createInvite).toHaveBeenCalledWith({ preset: 'helper', permissions: [] })
    expect(q<HTMLInputElement>('[data-test="invite-url"]')!.value).toBe(url)
    expect(body()).toContain('Anyone with this link can become your moderator')
    expect(wrapper.findAll('[data-test="invite-row"]')).toHaveLength(3)
    q<HTMLButtonElement>('[data-test="invite-copy"]')!.click()
    await flushPromises()
    expect(navigator.clipboard.writeText).toHaveBeenCalledWith(url)
  })

  it('says when the created invite expires, from its expiresAt (INVITE_TTL may be shorter)', async () => {
    await open()
    const warning = () => q('[data-test="invite-warning"]')!.textContent!.trim()
    // 24 h minus the request's round trip still reads "24 hours".
    const day = {
      ...invite('i9', 'open'),
      expiresAt: new Date(Date.now() + 86_400_000 - 2_000).toISOString(),
    }
    api.createInvite.mockResolvedValue({ invite: day, url })
    await openDialog()
    await create()
    expect(warning()).toBe(
      'Anyone with this link can become your moderator. It works once and expires in 24 hours.',
    )

    q<HTMLButtonElement>('[data-test="invite-done"]')!.click()
    await flushPromises()
    api.createInvite.mockResolvedValue({
      invite: {
        ...invite('i10', 'open'),
        expiresAt: new Date(Date.now() + 10 * 60_000).toISOString(),
      },
      url,
    })
    await openDialog()
    await create()
    expect(warning()).toContain('expires in 10 minutes.')
  })

  it('says when the created invite expires in Russian', async () => {
    api.listModerators.mockResolvedValue(structuredClone(list))
    wrapper = (await mountView(ModeratorsSection, '/settings', { attach: true, locale: 'ru' }))
      .wrapper
    await flushPromises()
    api.createInvite.mockResolvedValue({
      invite: { ...invite('i9', 'open'), expiresAt: inHours(2) },
      url,
    })
    await openDialog()
    await create()
    expect(q('[data-test="invite-warning"]')!.textContent!.trim()).toBe(
      'Любой, у кого есть эта ссылка, может стать вашим модератором. Она работает один раз, срок действия истекает через 2 часа.',
    )
  })

  it('moves focus to the link field after Create', async () => {
    await open()
    api.createInvite.mockResolvedValue({ invite: invite('i9', 'open'), url })
    await openDialog()
    await create()
    await flushPromises()
    expect(document.activeElement).toBe(q('[data-test="invite-url"]'))
  })

  it('selects the link and asks for a manual copy when the clipboard refuses', async () => {
    await open()
    api.createInvite.mockResolvedValue({ invite: invite('i9', 'open'), url })
    await openDialog()
    await create()
    q<HTMLInputElement>('[data-test="invite-url"]')!.blur()
    vi.mocked(navigator.clipboard.writeText).mockRejectedValue(new Error('denied'))
    q<HTMLButtonElement>('[data-test="invite-copy"]')!.click()
    await flushPromises()
    const input = q<HTMLInputElement>('[data-test="invite-url"]')!
    expect(document.activeElement).toBe(input)
    expect(input.selectionStart).toBe(0)
    expect(input.selectionEnd).toBe(url.length)
    const toast = useToast().toasts[0]
    expect(toast?.tone).toBe('danger')
    expect(toast?.message).toContain('Could not copy automatically')
  })

  it('lists the chosen preset permissions read-only', async () => {
    await open()
    await openDialog()
    expect(body()).toContain('Place bids')
    expect(body()).not.toContain('Refund redemptions')
    const radios = [...document.querySelectorAll<HTMLButtonElement>('[role="radio"]')]
    expect(radios.map((r) => r.textContent?.trim())).toEqual(['Helper', 'Moderator', 'Co-host'])
    radios[2]!.click()
    await flushPromises()
    expect(body()).toContain('Refund redemptions')
  })

  it('describes each preset by the permissions it grants (m4-design §3.2)', async () => {
    await open()
    await openDialog()
    const desc = () => q('.invite-dialog__desc')!.textContent!.trim()
    // Helper: placeBids, editLots, groupLots, viewAmounts; no changeAmounts or delete.
    expect(desc()).toBe(
      'Moves bids into lots, edits and groups lots. Can’t change amounts or delete.',
    )
    const radios = [...document.querySelectorAll<HTMLButtonElement>('[role="radio"]')]
    radios[1]!.click()
    await flushPromises()
    // Moderator: no changeAmounts, pickWinner or refunds.
    expect(desc()).toBe('Runs the board and timer. Can’t change amounts, pick a winner or refund.')
    radios[2]!.click()
    await flushPromises()
    expect(desc()).toBe('Everything except settings. For a trusted second streamer.')
  })

  it('describes the presets in Russian', async () => {
    api.listModerators.mockResolvedValue(structuredClone(list))
    wrapper = (await mountView(ModeratorsSection, '/settings', { attach: true, locale: 'ru' }))
      .wrapper
    await flushPromises()
    await openDialog()
    const desc = () => q('.invite-dialog__desc')!.textContent!.trim()
    expect(desc()).toBe(
      'Переносит ставки в лоты, редактирует и группирует лоты. Не меняет суммы и не удаляет.',
    )
    document.querySelectorAll<HTMLButtonElement>('[role="radio"]')[1]!.click()
    await flushPromises()
    expect(desc()).toBe(
      'Ведёт доску и таймер. Не меняет суммы, не выбирает победителя и не делает возвраты.',
    )
  })

  it('forgets the link when the dialog is closed and reopened', async () => {
    await open()
    api.createInvite.mockResolvedValue({ invite: invite('i9', 'open'), url })
    await openDialog()
    await create()
    expect(q('[data-test="invite-url"]')).not.toBeNull()
    q<HTMLButtonElement>('[data-test="modal-close"]')!.click()
    await flushPromises()
    await openDialog()
    expect(q('[data-test="invite-url"]')).toBeNull()
    expect(body()).not.toContain('SECRET')
  })

  describe('revoking', () => {
    const dialog = () => q('[data-test="revoke-dialog"]')
    async function askRevoke(index = 0) {
      await wrapper.findAll('[data-test="invite-revoke"]')[index]!.trigger('click')
      await flushPromises()
    }

    it('asks in a dialog, and Cancel revokes nothing', async () => {
      await open()
      const confirm = vi.spyOn(window, 'confirm')
      await askRevoke()
      expect(confirm).not.toHaveBeenCalled()
      expect(dialog()).not.toBeNull()
      expect(body()).toContain('Revoke this invite?')
      expect(body()).toContain('Its link will stop working.')
      q<HTMLButtonElement>('[data-test="revoke-cancel"]')!.click()
      await flushPromises()
      expect(dialog()).toBeNull()
      expect(api.revokeInvite).not.toHaveBeenCalled()
      expect(wrapper.findAll('[data-test="invite-row"]')).toHaveLength(2)
    })

    it('revokes the chosen invite on confirm', async () => {
      await open()
      const pending = deferred<void>()
      api.revokeInvite.mockReturnValue(pending.promise)
      await askRevoke(1)
      const button = q<HTMLButtonElement>('[data-test="revoke-confirm"]')!
      button.click()
      button.click()
      await flushPromises()
      expect(api.revokeInvite).toHaveBeenCalledTimes(1)
      expect(api.revokeInvite).toHaveBeenCalledWith('i5')
      expect(button.getAttribute('aria-busy')).toBe('true')

      pending.resolve()
      await flushPromises()
      expect(dialog()).toBeNull()
      expect(wrapper.findAll('[data-test="invite-row"]')).toHaveLength(1)
      expect(useToast().toasts[0]?.message).toBe('Invite revoked')
    })

    it('keeps the dialog open and says so when revoking fails', async () => {
      await open()
      api.revokeInvite.mockRejectedValue(new ApiError(503, 'unavailable', 'x'))
      await askRevoke()
      q<HTMLButtonElement>('[data-test="revoke-confirm"]')!.click()
      await flushPromises()
      expect(dialog()).not.toBeNull()
      expect(useToast().toasts[0]?.tone).toBe('danger')
      expect(wrapper.findAll('[data-test="invite-row"]')).toHaveLength(2)
    })

    it('asks in Russian', async () => {
      api.listModerators.mockResolvedValue(structuredClone(list))
      wrapper = (await mountView(ModeratorsSection, '/settings', { attach: true, locale: 'ru' }))
        .wrapper
      await flushPromises()
      await askRevoke()
      expect(body()).toContain('Отозвать приглашение?')
      expect(body()).toContain('Ссылка перестанет работать.')
      expect(q('[data-test="revoke-confirm"]')!.textContent).toContain('Отозвать')
      expect(q('[data-test="revoke-cancel"]')!.textContent).toContain('Отмена')
    })
  })

  describe('editing and removing', () => {
    const rowButton = (index: number, test: string) =>
      wrapper.findAll('[data-test="moderator-row"]')[index]!.get(`[data-test="${test}"]`)
    /** Save is off until something changes: turn on the first permission. */
    const toggleFirstPermission = async () => {
      q<HTMLElement>('[data-test="permission-editor"] [role="switch"]')!.click()
      await flushPromises()
    }

    it('opens the editor from a row, saves, and shows the returned row', async () => {
      await open()
      const updated = { ...list.items[0]!, preset: 'custom', permissions: ['refunds'], version: 2 }
      api.updateModerator.mockResolvedValue(updated)
      await rowButton(0, 'moderator-edit').trigger('click')
      await flushPromises()
      expect(q('[data-test="permission-editor"]')).not.toBeNull()
      // Save is in the dialog's bottom row, not under the permissions (PG-07).
      expect(q('.a-modal__footer [data-test="editor-save"]')).not.toBeNull()
      await toggleFirstPermission()
      q<HTMLButtonElement>('[data-test="editor-save"]')!.click()
      await flushPromises()
      expect(api.updateModerator).toHaveBeenCalledTimes(1)
      expect(q('[data-test="permission-editor"]')).toBeNull()
      expect(wrapper.findAll('[data-test="moderator-row"]')[0]!.text()).toContain('Custom')
    })

    it('pending rows, even over the plan limit, can be edited and removed', async () => {
      await open()
      const row = wrapper.findAll('[data-test="moderator-row"]')[2]!
      expect(row.find('[data-test="moderator-edit"]').exists()).toBe(true)
      expect(row.find('[data-test="moderator-remove"]').exists()).toBe(true)
    })

    it('after a conflict the editor stays open on the reloaded row', async () => {
      await open()
      api.updateModerator.mockRejectedValue(new ApiError(409, 'conflict', 'stale'))
      await rowButton(0, 'moderator-edit').trigger('click')
      await flushPromises()
      const fresh = structuredClone(list)
      fresh.items[0]!.permissions = ['refunds']
      fresh.items[0]!.version = 2
      api.listModerators.mockResolvedValue(fresh)
      await toggleFirstPermission()
      q<HTMLButtonElement>('[data-test="editor-save"]')!.click()
      await flushPromises()
      expect(api.listModerators).toHaveBeenCalledTimes(2)
      expect(q('[data-test="permission-editor"]')).not.toBeNull()
      const on = [...document.querySelectorAll('[role="switch"][aria-checked="true"]')]
      expect(on).toHaveLength(1)
      expect(body()).toContain('changed elsewhere')
    })

    it('asks before removing, and Cancel removes nothing', async () => {
      await open()
      await rowButton(1, 'moderator-remove').trigger('click')
      await flushPromises()
      expect(body()).toContain('Remove bob_tw?')
      q<HTMLButtonElement>('[data-test="remove-cancel"]')!.click()
      await flushPromises()
      expect(api.removeModerator).not.toHaveBeenCalled()
      expect(wrapper.findAll('[data-test="moderator-row"]')).toHaveLength(3)
    })

    it('names the moderator in Russian too', async () => {
      api.listModerators.mockResolvedValue(structuredClone(list))
      wrapper = (await mountView(ModeratorsSection, '/settings', { attach: true, locale: 'ru' }))
        .wrapper
      await flushPromises()
      await rowButton(1, 'moderator-remove').trigger('click')
      await flushPromises()
      expect(body()).toContain('Удалить модератора bob_tw?')
    })

    it('removes the row on confirm', async () => {
      await open()
      api.removeModerator.mockResolvedValue()
      await rowButton(1, 'moderator-remove').trigger('click')
      await flushPromises()
      q<HTMLButtonElement>('[data-test="remove-confirm"]')!.click()
      await flushPromises()
      expect(api.removeModerator).toHaveBeenCalledWith('g2')
      expect(q('[data-test="remove-dialog"]')).toBeNull()
      const rows = wrapper.findAll('[data-test="moderator-row"]')
      expect(rows).toHaveLength(2)
      expect(rows.map((r) => r.text()).join()).not.toContain('bob_tw')
    })

    it('keeps the dialog open and says so when removing fails', async () => {
      await open()
      api.removeModerator.mockRejectedValue(new ApiError(503, 'unavailable', 'x'))
      await rowButton(0, 'moderator-remove').trigger('click')
      await flushPromises()
      q<HTMLButtonElement>('[data-test="remove-confirm"]')!.click()
      await flushPromises()
      expect(q('[data-test="remove-dialog"]')).not.toBeNull()
      expect(useToast().toasts[0]?.tone).toBe('danger')
      expect(wrapper.findAll('[data-test="moderator-row"]')).toHaveLength(3)
    })
  })

  describe('live updates (QA: an accepted invite showed only after a reload)', () => {
    const accepted: ModeratorList = {
      ...structuredClone(list),
      items: [
        ...structuredClone(list.items),
        {
          id: 'g4',
          userId: 'u4',
          name: 'Dave',
          status: 'active',
          source: 'invite',
          preset: 'helper',
          permissions: [...presetPermissions.helper],
          version: 1,
        },
      ],
      invites: [invite('i1', 'used'), invite('i5', 'open', 'cohost')],
    }

    it('reloads the list on a moderators message, without a loading state', async () => {
      await open({ ...list, items: [] })
      expect(body()).toContain('No moderators yet.')
      const answer = deferred<ModeratorList>()
      api.listModerators.mockReturnValue(answer.promise)
      emitModeratorsChanged({ streamerId: 'u-me' })
      await flushPromises()
      expect(q('[aria-busy="true"]')).toBeNull()
      answer.resolve(structuredClone(accepted))
      await flushPromises()
      expect(api.listModerators).toHaveBeenCalledTimes(2)
      const rows = wrapper.findAll('[data-test="moderator-row"]')
      expect(rows).toHaveLength(4)
      expect(rows[3]!.text()).toContain('Dave')
      expect(wrapper.findAll('[data-test="invite-row"]')).toHaveLength(1)
    })

    it('reloads after a reconnect, and stops listening when unmounted', async () => {
      await open()
      emitRealtimeOpen()
      await flushPromises()
      expect(api.listModerators).toHaveBeenCalledTimes(2)
      wrapper.unmount()
      emitModeratorsChanged({ streamerId: 'u-me' })
      emitRealtimeOpen()
      await flushPromises()
      expect(api.listModerators).toHaveBeenCalledTimes(2)
    })

    it('keeps the list when the refetch fails', async () => {
      await open()
      api.listModerators.mockRejectedValue(new ApiError(503, 'unavailable', 'x'))
      emitModeratorsChanged({ streamerId: 'u-me' })
      await flushPromises()
      expect(wrapper.findAll('[data-test="moderator-row"]')).toHaveLength(3)
      expect(body()).not.toContain('Could not load moderators.')
    })

    it('an open editor keeps its draft while its moderator is still listed', async () => {
      await open()
      await wrapper
        .findAll('[data-test="moderator-row"]')[0]!
        .find('[data-test="moderator-edit"]')
        .trigger('click')
      await flushPromises()
      q<HTMLElement>('[data-test="permission-editor"] [role="switch"]')!.click()
      await flushPromises()
      const before = document.querySelectorAll('[role="switch"][aria-checked="true"]').length
      api.listModerators.mockResolvedValue(structuredClone(accepted))
      emitModeratorsChanged({ streamerId: 'u-me' })
      await flushPromises()
      expect(q('[data-test="permission-editor"]')).not.toBeNull()
      expect(document.querySelectorAll('[role="switch"][aria-checked="true"]')).toHaveLength(before)
    })

    it('closes the editor and the remove dialog of a moderator who is gone', async () => {
      await open()
      await wrapper
        .findAll('[data-test="moderator-row"]')[0]!
        .find('[data-test="moderator-edit"]')
        .trigger('click')
      await flushPromises()
      const left = structuredClone(list)
      left.items = left.items.slice(1)
      api.listModerators.mockResolvedValue(left)
      emitModeratorsChanged({ streamerId: 'u-me' })
      await flushPromises()
      expect(q('[data-test="permission-editor"]')).toBeNull()
      expect(useToast().toasts[0]?.message).toBe('This moderator is no longer on your team.')

      await wrapper
        .findAll('[data-test="moderator-row"]')[0]!
        .find('[data-test="moderator-remove"]')
        .trigger('click')
      await flushPromises()
      expect(q('[data-test="remove-dialog"]')).not.toBeNull()
      api.listModerators.mockResolvedValue({ ...left, items: left.items.slice(1) })
      emitModeratorsChanged({ streamerId: 'u-me' })
      await flushPromises()
      expect(q('[data-test="remove-dialog"]')).toBeNull()
    })

    it('closes the revoke dialog of an invite that was used meanwhile', async () => {
      await open()
      await wrapper
        .findAll('[data-test="invite-row"]')[0]!
        .find('[data-test="invite-revoke"]')
        .trigger('click')
      await flushPromises()
      expect(q('[data-test="revoke-dialog"]')).not.toBeNull()
      api.listModerators.mockResolvedValue(structuredClone(accepted))
      emitModeratorsChanged({ streamerId: 'u-me' })
      await flushPromises()
      expect(q('[data-test="revoke-dialog"]')).toBeNull()
      expect(api.revokeInvite).not.toHaveBeenCalled()
    })
  })

  it('explains the open-invite limit', async () => {
    await open()
    api.createInvite.mockRejectedValue(
      new ApiError(409, 'limit', 'limit', undefined, { limit: 'invites' }),
    )
    await openDialog()
    await create()
    expect(body()).toContain('You have 10 open invites. Revoke one to create another.')
  })

  it('explains rate limiting', async () => {
    await open()
    api.createInvite.mockRejectedValue(new ApiError(429, 'rate_limited', 'slow', 30))
    await openDialog()
    await create()
    expect(body()).toContain('Too many invites created. Try again in 30 s.')
  })

  it('explains the daily cap instead of counting down an hour in seconds', async () => {
    await open()
    // The server answers the 20-a-day cap with Retry-After: 3600.
    api.createInvite.mockRejectedValue(new ApiError(429, 'rate_limited', 'today', 3600))
    await openDialog()
    await create()
    expect(body()).toContain('You can create up to 20 invites a day. Try again later.')
    expect(body()).not.toContain('3600')
  })

  it('explains the daily cap in Russian', async () => {
    api.listModerators.mockResolvedValue(structuredClone(list))
    wrapper = (await mountView(ModeratorsSection, '/settings', { attach: true, locale: 'ru' }))
      .wrapper
    await flushPromises()
    api.createInvite.mockRejectedValue(new ApiError(429, 'rate_limited', 'today', 3600))
    await openDialog()
    await create()
    expect(body()).toContain('Можно создать не больше 20 приглашений в день. Попробуйте позже.')
  })

  it('offers the Twitch import as a plain link, with the Helper note', async () => {
    await open()
    const link = wrapper.get('[data-test="import-open"]')
    expect(link.element.tagName).toBe('A')
    expect(link.attributes('href')).toBe(
      '/api/v1/moderators/twitch/import?returnTo=%2Fsettings%23moderators',
    )
    expect(link.text()).toBe('Import from Twitch')
    expect(wrapper.get('[data-test="import-note"]').text()).toBe(
      'Imported moderators start as Helper. You can change that afterwards.',
    )
  })

  it('has the import link and note in Russian', async () => {
    api.listModerators.mockResolvedValue(structuredClone(list))
    wrapper = (await mountView(ModeratorsSection, '/settings', { attach: true, locale: 'ru' }))
      .wrapper
    await flushPromises()
    expect(wrapper.get('[data-test="import-open"]').text()).toBe('Импортировать из Twitch')
    // The note names the preset as the role picker does.
    expect(wrapper.get('[data-test="import-note"]').text()).toBe(
      'Импортированные модераторы получают роль «Помощник». Позже её можно изменить.',
    )
  })

  it('shows a retry banner when loading fails', async () => {
    await open(new ApiError(500, 'internal', 'x'))
    expect(wrapper.text()).toContain('Could not load moderators')
    api.listModerators.mockResolvedValue(structuredClone(list))
    await wrapper.get('[data-test="moderators-retry"]').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-test="moderator-row"]')).toHaveLength(3)
  })
})
