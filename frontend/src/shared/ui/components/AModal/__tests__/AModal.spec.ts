import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'
import AModal from '../AModal.vue'

const Host = defineComponent({
  components: { AModal },
  setup() {
    const open = ref(false)
    return { open }
  },
  template: `
    <div>
      <button id="opener" @click="open = true">Open</button>
      <AModal v-model:open="open" title="Split bid" close-label="Close">
        <input id="first" />
        <template #footer><button id="last">OK</button></template>
      </AModal>
    </div>`,
})

afterEach(() => {
  document.body.innerHTML = ''
  document.body.style.overflow = ''
})

async function openModal() {
  const wrapper = mount(Host, { attachTo: document.body })
  const opener = document.getElementById('opener') as HTMLButtonElement
  opener.focus()
  opener.click()
  await flushPromises()
  return { wrapper, opener }
}

describe('AModal', () => {
  it('renders a labelled modal dialog and moves focus inside', async () => {
    const { wrapper } = await openModal()
    const dialog = document.querySelector('[role="dialog"]') as HTMLElement
    expect(dialog.getAttribute('aria-modal')).toBe('true')
    const title = document.getElementById(dialog.getAttribute('aria-labelledby') ?? '')
    expect(title?.textContent).toBe('Split bid')
    expect(dialog.contains(document.activeElement)).toBe(true)
    expect(document.body.style.overflow).toBe('hidden')
    wrapper.unmount()
  })

  it('closes on Escape and returns focus to the opener', async () => {
    const { wrapper, opener } = await openModal()
    const dialog = document.querySelector('[role="dialog"]') as HTMLElement
    dialog.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(document.activeElement).toBe(opener)
    expect(document.body.style.overflow).toBe('')
    wrapper.unmount()
  })

  it('traps Tab inside the dialog', async () => {
    const { wrapper } = await openModal()
    const last = document.getElementById('last') as HTMLButtonElement
    last.focus()
    const event = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
    last.dispatchEvent(event)
    expect(event.defaultPrevented).toBe(true)
    // first focusable is the close button in the header
    expect(document.activeElement?.getAttribute('aria-label')).toBe('Close')
    wrapper.unmount()
  })

  it('closes from the close button', async () => {
    const { wrapper } = await openModal()
    ;(document.querySelector('[aria-label="Close"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    wrapper.unmount()
  })
})
