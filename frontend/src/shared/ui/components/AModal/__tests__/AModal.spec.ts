import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'
import { onlySheetsOpen } from '../../../composables/openModals'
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

  it('beside the page: the page stays in use, Escape closes it only from inside', async () => {
    const Beside = defineComponent({
      components: { AModal },
      setup: () => ({ open: ref(false) }),
      template: `
        <div>
          <button id="opener" @click="open = true">Log</button>
          <button id="timer">Pause</button>
          <AModal v-model:open="open" title="Log" close-label="Close" placement="start">
            <input id="first" />
          </AModal>
        </div>`,
    })
    const wrapper = mount(Beside, { attachTo: document.body })
    const el = (id: string) => document.getElementById(id) as HTMLElement
    const press = (key: string) =>
      document.activeElement?.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }))
    el('opener').focus()
    el('opener').click()
    await flushPromises()
    const dialog = document.querySelector('[role="dialog"]') as HTMLElement
    expect(dialog.contains(document.activeElement)).toBe(true)
    expect(dialog.hasAttribute('aria-modal')).toBe(false)
    expect(document.body.style.overflow).not.toBe('hidden')

    el('timer').focus()
    press('Escape')
    await flushPromises()
    expect(wrapper.vm.open).toBe(true)
    // Closed while the focus is elsewhere: it stays there.
    wrapper.vm.open = false
    await flushPromises()
    expect(document.activeElement).toBe(el('timer'))

    el('opener').focus()
    el('opener').click()
    await flushPromises()
    press('Escape')
    await flushPromises()
    expect(wrapper.vm.open).toBe(false)
    expect(document.activeElement).toBe(el('opener'))
    wrapper.unmount()
  })

  it('leaves the focus in a dialog that opened before it closed', async () => {
    const { wrapper } = await openModal()
    const second = mount(AModal, {
      props: { open: true, title: 'Winner', closeLabel: 'Close it' },
      attachTo: document.body,
    })
    await flushPromises()
    wrapper.vm.open = false
    await flushPromises()
    expect(document.activeElement?.getAttribute('aria-label')).toBe('Close it')
    second.unmount()
    wrapper.unmount()
  })

  it('starts on the close button, on the asked element, or where the content put the focus', async () => {
    const focused = async (template: string, props: Record<string, string> = {}) => {
      const wrapper = mount(AModal, {
        props: { open: true, title: 'New lot', closeLabel: 'Close', ...props },
        slots: { default: defineComponent({ template, mounted: own }) },
        attachTo: document.body,
      })
      await flushPromises()
      const active = document.activeElement
      const name = active?.id || active?.getAttribute('aria-label')
      wrapper.unmount()
      return name
    }
    function own() {
      document.querySelector<HTMLElement>('.own')?.focus()
    }
    expect(await focused('<input id="field" />')).toBe('Close')
    expect(await focused('<input id="field" />', { initialFocus: 'input' })).toBe('field')
    expect(await focused('<input id="field" class="own" />')).toBe('field')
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

  it('a persistent dialog ignores its close button, Escape and the scrim (H12)', async () => {
    const Persistent = defineComponent({
      components: { AModal },
      setup: () => ({ open: ref(true) }),
      template: `<AModal v-model:open="open" title="Saving" close-label="Close" persistent>
        <p>busy</p></AModal>`,
    })
    const wrapper = mount(Persistent, { attachTo: document.body })
    await flushPromises()
    const button = document.querySelector('[data-test="modal-close"]') as HTMLButtonElement
    expect(button.getAttribute('aria-disabled')).toBe('true')
    button.click()
    const dialog = document.querySelector('[role="dialog"]') as HTMLElement
    dialog.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    ;(document.querySelector('.a-modal') as HTMLElement).click()
    await flushPromises()
    expect(document.querySelector('[role="dialog"]')).not.toBeNull()
    wrapper.unmount()
  })

  it('the close button is a 44 px target on touch screens only (m4-design §8)', async () => {
    const Open = defineComponent({
      components: { AModal },
      setup: () => ({ open: ref(true) }),
      template: `<AModal v-model:open="open" title="T" close-label="Close"><p>x</p></AModal>`,
    })
    const wrapper = mount(Open, { attachTo: document.body })
    await flushPromises()
    const button = document.querySelector('[data-test="modal-close"]')!
    expect(button.classList).toContain('a-modal__close')
    expect(button.classList).toContain('a-icon-button--md') // 40 px on desktop, as before
    // jsdom applies no media queries: check the rule itself (the browser check is in QA). The
    // design system grows md icon buttons on touch screens (touchTargets.spec.ts).
    const source = readFileSync(resolve(__dirname, '../../AIconButton/AIconButton.vue'), 'utf8')
    const rule = /@media \(pointer: coarse\) \{\s*([^{]*)\{([^}]*)\}/.exec(source)
    expect(rule?.[1]).toContain('.a-icon-button--md')
    expect(rule?.[2]).toMatch(/width: var\(--touch-target-min\)/)
    expect(rule?.[2]).toMatch(/height: var\(--touch-target-min\)/)
    const tokens = readFileSync(resolve(__dirname, '../../../tokens/tokens.css'), 'utf8')
    expect(tokens).toMatch(/--touch-target-min: 44px;/)
    wrapper.unmount()
  })

  it('reports itself while open, so toasts on phones keep clear of side sheets', async () => {
    const Sheets = defineComponent({
      components: { AModal },
      setup: () => ({ sheet: ref(true), dialog: ref(false) }),
      template: `
        <div>
          <AModal v-model:open="sheet" title="Log" placement="end"><p>x</p></AModal>
          <AModal v-model:open="dialog" title="Undo"><p>y</p></AModal>
        </div>`,
    })
    const wrapper = mount(Sheets, { attachTo: document.body })
    await flushPromises()
    expect(onlySheetsOpen.value).toBe(true)
    // A centred dialog (a bottom sheet on phones) on top: toasts go back to the top.
    ;(wrapper.vm as unknown as { dialog: boolean }).dialog = true
    await flushPromises()
    expect(onlySheetsOpen.value).toBe(false)
    ;(wrapper.vm as unknown as { dialog: boolean }).dialog = false
    await flushPromises()
    expect(onlySheetsOpen.value).toBe(true)
    wrapper.unmount()
    expect(onlySheetsOpen.value).toBe(false)
  })

  it.each(['disabled', 'gone'])('keeps the focus when its element is %s', async (how) => {
    const { wrapper } = await openModal()
    const last = document.getElementById('last') as HTMLButtonElement
    last.focus()
    if (how === 'disabled') last.disabled = true
    else last.remove()
    await flushPromises()
    await new Promise((resolve) => requestAnimationFrame(resolve))
    const dialog = document.querySelector('[role="dialog"]')
    expect(document.activeElement).toBe(dialog)
    dialog!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    wrapper.unmount()
  })
})
