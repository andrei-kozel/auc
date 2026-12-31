import { afterEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises } from '@vue/test-utils'
import { json, mockApi } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import type { Me } from '@/shared/api/generated/dto'
import { defaultSettings } from '@/features/settings/store'
import { useToast } from '@/shared/ui'
import { menuAction } from '@/features/auction/__tests__/boardHarness'
import OwnListEditor from '../components/OwnListEditor.vue'
import { MaxWheelImportBytes } from '../importList'
import { useOwnWheelStore } from '../store'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

const page = () => new DOMWrapper(document.body)
const mounted: { unmount: () => void }[] = []

async function mountEditor() {
  mockApi({
    'GET /api/v1/settings': () => json(200, defaultSettings()),
    'GET /api/v1/wheel': () =>
      json(200, { version: 1, items: [{ name: 'Alice', amount: 2 }], spin: null }),
  })
  const view = await mountView(OwnListEditor, '/wheel?source=own', {
    me,
    props: { locked: false },
    attach: true,
  })
  mounted.push(view.wrapper)
  await useOwnWheelStore().load()
  await flushPromises()
  return view
}

afterEach(() => {
  for (const wrapper of mounted.splice(0)) wrapper.unmount()
  useToast().clearAll()
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
})

describe('OwnListEditor', () => {
  it('a Clear confirmed after a spin started changes nothing (M3 review L19)', async () => {
    const { wrapper } = await mountEditor()
    await menuAction(wrapper, 'own-more-actions', 'own-clear')
    expect(page().find('[data-test="own-ask"]').exists()).toBe(true)
    await wrapper.setProps({ locked: true }) // another tab spun the list
    await page().find('[data-test="own-ask-confirm"]').trigger('click')
    await flushPromises()
    expect(useOwnWheelStore().items).toEqual([{ name: 'Alice', amount: 2 }])
    expect(useOwnWheelStore().dirty).toBe(false)
    expect(page().find('[data-test="own-ask"]').exists()).toBe(false)
  })

  it('measures a pasted text in bytes of UTF-8, as the limit is (nit)', async () => {
    const { wrapper } = await mountEditor()
    const paste = wrapper.find('[data-test="own-paste"] textarea').exists()
      ? wrapper.find('[data-test="own-paste"] textarea')
      : wrapper.find('[data-test="own-paste"]')
    // Fewer characters than the limit, more bytes (3 each).
    await paste.setValue('€'.repeat(Math.floor(MaxWheelImportBytes / 3) + 1))
    expect(wrapper.find('[data-test="own-paste-too-big"]').exists()).toBe(true)
    await paste.setValue('€'.repeat(Math.floor(MaxWheelImportBytes / 3)))
    expect(wrapper.find('[data-test="own-paste-too-big"]').exists()).toBe(false)
  })
})
