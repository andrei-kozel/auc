import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { ApiError } from '@/shared/api/http'
import type { Moderator } from '@/shared/api/contract'
import { mountView } from '@/__tests__/mountView'
import * as moderatorsApi from '../api'
import { useModeratorsStore } from '../store'
import PermissionEditor from '../components/PermissionEditor.vue'

vi.mock('../api')
const api = vi.mocked(moderatorsApi)

const allNames = [
  'placeBids',
  'editLots',
  'split',
  'delete',
  'changeAmounts',
  'reviewAI',
  'timer',
  'pickWinner',
  'refunds',
  'viewAmounts',
  'undoOthers',
  'groupLots',
  'editSettings',
  'rollback',
]

const moderator: Moderator = {
  id: 'g1',
  userId: 'u1',
  name: 'Alice',
  status: 'active',
  source: 'invite',
  preset: 'helper',
  permissions: ['placeBids', 'editLots', 'groupLots'],
  version: 3,
}

let wrapper: VueWrapper
async function mountEditor(mod: Moderator = moderator) {
  const result = await mountView(PermissionEditor, '/settings', { props: { moderator: mod } })
  wrapper = result.wrapper
  await flushPromises()
}
const toggles = () => wrapper.findAll('[role="switch"]')
const select = () => wrapper.get('select').element as HTMLSelectElement
const checked = () =>
  toggles()
    .map((s, i) => (s.attributes('aria-checked') === 'true' ? allNames[i] : null))
    .filter(Boolean)

beforeEach(() => {
  vi.resetAllMocks()
  useToast().clearAll()
})
afterEach(() => wrapper?.unmount())

describe('PermissionEditor', () => {
  it('shows the preset and one toggle per permission in the documented order', async () => {
    await mountEditor()
    expect(select().value).toBe('helper')
    expect(toggles()).toHaveLength(14)
    const labels = wrapper.findAll('.a-switch__label').map((l) => l.text())
    expect(labels[0]).toBe('Place bids')
    expect(labels[13]).toBe('Roll back the auction')
    expect(checked()).toEqual(['placeBids', 'editLots', 'groupLots'])
    expect(wrapper.text()).not.toContain('(changed)')
  })

  it('toggling marks it changed and switches the preset to Custom', async () => {
    await mountEditor()
    await toggles()[8]!.trigger('click')
    expect(select().value).toBe('custom')
    expect(wrapper.text()).toContain('(changed)')
    await toggles()[8]!.trigger('click')
    expect(select().value).toBe('helper')
    expect(wrapper.text()).not.toContain('(changed)')
  })

  it('a toggled set that equals a preset shows that preset', async () => {
    await mountEditor()
    // helper + split + delete + reviewAI + timer + undoOthers = moderator
    for (const i of [2, 3, 5, 6, 10]) await toggles()[i]!.trigger('click')
    expect(select().value).toBe('moderator')
  })

  it('choosing a preset replaces the toggles with its set', async () => {
    await mountEditor()
    await wrapper.get('select').setValue('cohost')
    expect(checked()).toHaveLength(13)
    expect(checked()).not.toContain('editSettings')
    expect(wrapper.text()).toContain('(changed)')
  })

  it('saves version, shown preset and the full list, then emits saved', async () => {
    await mountEditor()
    const saved: Moderator = { ...moderator, preset: 'custom', version: 4 }
    api.updateModerator.mockResolvedValue(saved)
    await toggles()[8]!.trigger('click')
    await wrapper.get('[data-test="editor-save"]').trigger('click')
    await flushPromises()
    expect(api.updateModerator).toHaveBeenCalledWith('g1', {
      version: 3,
      preset: 'custom',
      permissions: ['placeBids', 'editLots', 'refunds', 'groupLots'],
    })
    expect(wrapper.emitted('saved')![0]).toEqual([saved])
  })

  it('edits a pending moderator too', async () => {
    await mountEditor({ ...moderator, status: 'pending', blocked: 'limit' })
    api.updateModerator.mockResolvedValue(moderator)
    await wrapper.get('[data-test="editor-save"]').trigger('click')
    await flushPromises()
    expect(api.updateModerator).toHaveBeenCalledTimes(1)
  })

  it('on a conflict says so, reloads the list and closes', async () => {
    await mountEditor()
    api.updateModerator.mockRejectedValue(
      new ApiError(409, 'conflict', 'stale', undefined, { seq: 5 }),
    )
    api.listModerators.mockResolvedValue({ items: [], invites: [], limit: 0 })
    await wrapper.get('[data-test="editor-save"]').trigger('click')
    await flushPromises()
    expect(api.listModerators).toHaveBeenCalledTimes(1)
    expect(useModeratorsStore().status).toBe('ready')
    expect(useToast().toasts[0]?.message).toBe(
      'This moderator was changed elsewhere. The list is reloaded.',
    )
    expect(wrapper.emitted('cancel')).toHaveLength(1)
    expect(wrapper.emitted('saved')).toBeUndefined()
  })

  it('shows the generic message on other errors and stays open', async () => {
    await mountEditor()
    api.updateModerator.mockRejectedValue(new ApiError(503, 'unavailable', 'x'))
    await wrapper.get('[data-test="editor-save"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBe('Could not save the changes. Try again.')
    expect(wrapper.emitted('cancel')).toBeUndefined()
  })

  it('Cancel emits cancel', async () => {
    await mountEditor()
    await wrapper.get('[data-test="editor-cancel"]').trigger('click')
    expect(wrapper.emitted('cancel')).toHaveLength(1)
  })
})
