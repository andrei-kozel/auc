import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { ApiError } from '@/shared/api/http'
import type { Moderator } from '@/shared/api/contract'
import { mountView } from '@/__tests__/mountView'
import * as moderatorsApi from '../api'
import en from '@/shared/i18n/messages/en'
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
  permissions: ['placeBids', 'editLots', 'viewAmounts', 'groupLots'],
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
const saveButton = () => wrapper.get('[data-test="editor-save"]')
const noneHint = 'Turn on at least one permission. To take all access away, remove the moderator.'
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
    expect(labels).toEqual(
      allNames.map(
        (name) => en.moderators.permissions[name as keyof typeof en.moderators.permissions],
      ),
    )
    expect(checked()).toEqual(['placeBids', 'editLots', 'viewAmounts', 'groupLots'])
    expect(wrapper.text()).not.toContain('(changed)')
  })

  it('toggling keeps the picked preset and marks it changed (Helper (changed))', async () => {
    await mountEditor()
    await toggles()[8]!.trigger('click')
    expect(select().value).toBe('helper')
    expect(wrapper.find('[data-test="editor-preset-changed"]').text()).toBe('(changed)')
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
    expect(wrapper.text()).not.toContain('(changed)')
  })

  it('with Custom picked, a set matching no preset stays Custom', async () => {
    await mountEditor()
    await wrapper.get('select').setValue('custom')
    await toggles()[8]!.trigger('click')
    expect(select().value).toBe('custom')
    expect(wrapper.text()).not.toContain('(changed)')
  })

  it('saves version, shown preset and the full list, then emits saved', async () => {
    await mountEditor()
    const saved: Moderator = { ...moderator, version: 4 }
    api.updateModerator.mockResolvedValue(saved)
    await toggles()[8]!.trigger('click')
    await wrapper.get('[data-test="editor-save"]').trigger('click')
    await flushPromises()
    expect(api.updateModerator).toHaveBeenCalledWith('g1', {
      version: 3,
      preset: 'helper',
      permissions: ['placeBids', 'editLots', 'refunds', 'viewAmounts', 'groupLots'],
    })
    expect(wrapper.emitted('saved')![0]).toEqual([saved])
  })

  it('edits a pending moderator too', async () => {
    await mountEditor({ ...moderator, status: 'pending', blocked: 'limit' })
    api.updateModerator.mockResolvedValue(moderator)
    await toggles()[8]!.trigger('click')
    await wrapper.get('[data-test="editor-save"]').trigger('click')
    await flushPromises()
    expect(api.updateModerator).toHaveBeenCalledTimes(1)
  })

  it('on a conflict reloads the list and resets the editor to the fresh row', async () => {
    await mountEditor()
    api.updateModerator.mockRejectedValueOnce(
      new ApiError(409, 'conflict', 'stale', undefined, { seq: 5 }),
    )
    const fresh: Moderator = {
      ...moderator,
      preset: 'custom',
      permissions: ['refunds'],
      version: 5,
    }
    api.listModerators.mockResolvedValue({ items: [fresh], invites: [], limit: 0 })
    await toggles()[0]!.trigger('click')
    await wrapper.get('[data-test="editor-save"]').trigger('click')
    await flushPromises()
    expect(api.listModerators).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[role="alert"]').text()).toBe(
      'This moderator was changed elsewhere. The list is reloaded.',
    )
    expect(checked()).toEqual(['refunds'])
    expect(select().value).toBe('custom')
    expect(wrapper.text()).not.toContain('(changed)')
    expect(wrapper.emitted('cancel')).toBeUndefined()
    expect(saveButton().attributes('disabled')).toBeDefined()

    api.updateModerator.mockResolvedValue(fresh)
    await toggles()[0]!.trigger('click')
    await saveButton().trigger('click')
    await flushPromises()
    expect(api.updateModerator).toHaveBeenLastCalledWith('g1', {
      version: 5,
      preset: 'custom',
      permissions: ['placeBids', 'refunds'],
    })
  })

  it('on a conflict closes with the message when the moderator is gone', async () => {
    await mountEditor()
    api.updateModerator.mockRejectedValue(new ApiError(409, 'conflict', 'stale'))
    api.listModerators.mockResolvedValue({ items: [], invites: [], limit: 0 })
    await toggles()[8]!.trigger('click')
    await wrapper.get('[data-test="editor-save"]').trigger('click')
    await flushPromises()
    expect(useToast().toasts[0]?.message).toBe(
      'This moderator was changed elsewhere. The list is reloaded.',
    )
    expect(wrapper.emitted('cancel')).toHaveLength(1)
  })

  it('on a conflict shows the generic message when the reload fails', async () => {
    await mountEditor()
    api.updateModerator.mockRejectedValue(new ApiError(409, 'conflict', 'stale'))
    api.listModerators.mockRejectedValue(new ApiError(503, 'unavailable', 'x'))
    await toggles()[8]!.trigger('click')
    await wrapper.get('[data-test="editor-save"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBe('Could not save the changes. Try again.')
    expect(wrapper.emitted('cancel')).toBeUndefined()
  })

  it('shows the generic message on other errors and stays open', async () => {
    await mountEditor()
    api.updateModerator.mockRejectedValue(new ApiError(503, 'unavailable', 'x'))
    await toggles()[8]!.trigger('click')
    await wrapper.get('[data-test="editor-save"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBe('Could not save the changes. Try again.')
    expect(wrapper.emitted('cancel')).toBeUndefined()
  })

  it('Save is off until something changes', async () => {
    await mountEditor()
    expect(saveButton().attributes('disabled')).toBeDefined()
    await saveButton().trigger('click')
    await flushPromises()
    expect(api.updateModerator).not.toHaveBeenCalled()
    await toggles()[8]!.trigger('click')
    expect(saveButton().attributes('disabled')).toBeUndefined()
    await toggles()[8]!.trigger('click')
    expect(saveButton().attributes('disabled')).toBeDefined()
  })

  // The server refuses an empty set (400), which a retry never fixes: Remove is the way.
  it('with every permission off Save is off and the hint points to Remove', async () => {
    await mountEditor()
    expect(wrapper.text()).not.toContain(noneHint)
    for (const i of [0, 1, 9, 11]) await toggles()[i]!.trigger('click')
    expect(checked()).toEqual([])
    expect(wrapper.text()).toContain('(changed)')
    const hint = wrapper.get('[data-test="editor-none"]')
    expect(hint.text()).toBe(noneHint)
    expect(saveButton().attributes('disabled')).toBeDefined()
    expect(saveButton().attributes('aria-describedby')).toBe(hint.attributes('id'))
    await saveButton().trigger('click')
    await flushPromises()
    expect(api.updateModerator).not.toHaveBeenCalled()
    await toggles()[0]!.trigger('click')
    expect(wrapper.find('[data-test="editor-none"]').exists()).toBe(false)
    expect(saveButton().attributes('disabled')).toBeUndefined()
  })

  it('Cancel emits cancel', async () => {
    await mountEditor()
    await wrapper.get('[data-test="editor-cancel"]').trigger('click')
    expect(wrapper.emitted('cancel')).toHaveLength(1)
  })
})
