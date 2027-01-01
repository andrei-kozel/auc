import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'
import APopover from '../APopover.vue'

const Host = defineComponent({
  components: { APopover },
  props: {
    placement: { type: String, default: 'bottom-start' },
    cover: Boolean,
    beside: { type: String, default: undefined },
  },
  setup: () => ({ open: ref(false) }),
  template: `
    <div>
      <div id="scroller" style="overflow: auto; max-height: 40px">
        <APopover v-model:open="open" label="Contributors" :placement="placement" :width="200" :cover="cover" :beside="beside">
          <template #trigger="{ toggle, triggerProps }">
            <button id="trigger" v-bind="triggerProps" @click="toggle">by kira +4</button>
          </template>
          <p>5 contributors</p>
          <button id="inner">inside</button>
        </APopover>
      </div>
      <button id="outside">outside</button>
    </div>`,
})

function panel(): HTMLElement | null {
  return document.querySelector<HTMLElement>('[role="dialog"]')
}

/** jsdom has no layout: give the trigger's wrapper and the panel a size. */
function layout(trigger: DOMRect, panelHeight = 120) {
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (
    this: HTMLElement,
  ) {
    return this.classList.contains('a-popover') ? trigger : new DOMRect(0, 0, 0, 0)
  })
  vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockImplementation(function (
    this: HTMLElement,
  ) {
    return this.classList.contains('a-popover__panel') ? panelHeight : 0
  })
}

async function openPopover(placement = 'bottom-start', cover = false, beside?: string) {
  const wrapper = mount(Host, { attachTo: document.body, props: { placement, cover, beside } })
  await wrapper.get('#trigger').trigger('click')
  await flushPromises()
  return wrapper
}

afterEach(() => {
  vi.restoreAllMocks()
  document.body.innerHTML = ''
})

describe('APopover', () => {
  it('toggles with aria-expanded and moves focus to the first control in the panel', async () => {
    const wrapper = await openPopover()
    const trigger = wrapper.get('#trigger')
    expect(trigger.attributes('aria-expanded')).toBe('true')
    expect(panel()?.id).toBe(trigger.attributes('aria-controls'))
    expect(document.activeElement).toBe(document.getElementById('inner'))
    await trigger.trigger('click')
    await flushPromises()
    expect(trigger.attributes('aria-expanded')).toBe('false')
    wrapper.unmount()
  })

  it('renders the panel outside any scroll container (teleported to body, fixed)', async () => {
    const wrapper = await openPopover()
    const scroller = document.getElementById('scroller')!
    expect(panel()).not.toBeNull()
    expect(scroller.contains(panel())).toBe(false)
    expect(wrapper.element.contains(panel())).toBe(false)
    expect(document.body.contains(panel())).toBe(true)
    expect(getComputedStyle(panel()!).position).toBe('fixed')
    wrapper.unmount()
  })

  it('stands to the left of the element named by `beside`, else where it would anyway', async () => {
    const card = (left: number, top: number) =>
      vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (
        this: HTMLElement,
      ) {
        if (this.id === 'scroller') return new DOMRect(left, top, 300, 200)
        if (this.classList.contains('a-popover')) return new DOMRect(left + 20, 400, 80, 30)
        return new DOMRect(0, 0, 0, 0)
      })
    layout(new DOMRect(0, 0, 0, 0))
    card(600, 300)
    const wrapper = await openPopover('bottom-start', false, '#scroller')
    expect(panel()?.style.left).toBe('392px')
    expect(panel()?.style.top).toBe('300px')
    wrapper.unmount()
    // Too low to stand level with it: up to the window's edge.
    card(600, window.innerHeight - 50)
    const low = await openPopover('bottom-start', false, '#scroller')
    expect(panel()?.style.top).toBe(`${window.innerHeight - 8 - 120}px`)
    low.unmount()
    // No room to the left of it.
    card(150, 300)
    const narrow = await openPopover('bottom-start', false, '#scroller')
    expect(panel()?.style.left).toBe('170px')
    expect(panel()?.style.top).toBe('438px')
    narrow.unmount()
  })

  it('opens below the trigger, aligned to its start edge', async () => {
    layout(new DOMRect(100, 200, 80, 30))
    const wrapper = await openPopover()
    expect(panel()?.style.top).toBe('238px') // 230 + 8 gap
    expect(panel()?.style.left).toBe('100px')
    expect(panel()?.style.visibility).toBe('')
    wrapper.unmount()
  })

  it('flips above when there is no room below, and stays inside the viewport', async () => {
    const vh = window.innerHeight
    const vw = window.innerWidth
    layout(new DOMRect(vw - 40, vh - 50, 30, 30))
    const wrapper = await openPopover('bottom-start')
    expect(panel()?.classList).toContain('a-popover__panel--top')
    expect(panel()?.style.top).toBe(`${vh - 50 - 8 - 120}px`)
    // 200 px wide from the trigger's left would overflow: shifted back in.
    expect(panel()?.style.left).toBe(`${vw - 200 - 8}px`)
    wrapper.unmount()
  })

  it('covers its trigger, whole, when neither side has room and `cover` is set', async () => {
    // A 768 px window: 432 px below the trigger, less above it, 500 needed.
    layout(new DOMRect(100, 300, 90, 20), 500)
    await openPopover('bottom-start', true)
    expect(panel()?.style.maxHeight).toBe('')
    expect(panel()?.style.top).toBe('260px')
  })

  it('aligns to the trigger end for *-end placements', async () => {
    layout(new DOMRect(400, 100, 40, 30))
    const wrapper = await openPopover('bottom-end')
    expect(panel()?.style.left).toBe('240px') // 440 − 200
    wrapper.unmount()
  })

  it('closes when the trigger scrolls out of view', async () => {
    let top = 100
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (
      this: HTMLElement,
    ) {
      return this.classList.contains('a-popover') ? new DOMRect(10, top, 40, 30) : new DOMRect()
    })
    const wrapper = await openPopover()
    expect(panel()).not.toBeNull()
    top = -200
    document.getElementById('scroller')!.dispatchEvent(new Event('scroll'))
    await vi.waitFor(() => expect(panel()).toBeNull())
    wrapper.unmount()
  })

  it('closes on Escape inside the panel and returns focus to the trigger', async () => {
    const wrapper = await openPopover()
    panel()!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(panel()).toBeNull()
    expect(document.activeElement).toBe(wrapper.get('#trigger').element)
    wrapper.unmount()
  })

  it('stays open on pointerdown inside the teleported panel; closes outside', async () => {
    const wrapper = await openPopover()
    document.getElementById('inner')!.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await flushPromises()
    expect(panel()).not.toBeNull()
    document.getElementById('outside')!.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await flushPromises()
    expect(panel()).toBeNull()
    wrapper.unmount()
  })

  it('Tab past the last control closes and returns to the trigger', async () => {
    const wrapper = await openPopover()
    const inner = document.getElementById('inner')!
    inner.focus()
    const tab = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
    inner.dispatchEvent(tab)
    await flushPromises()
    expect(tab.defaultPrevented).toBe(true)
    expect(panel()).toBeNull()
    expect(document.activeElement).toBe(wrapper.get('#trigger').element)
    wrapper.unmount()
  })

  it('focuses only once the panel is visible (browsers skip hidden elements; QA BUG-A)', async () => {
    const seen: string[] = []
    const focus = HTMLElement.prototype.focus
    vi.spyOn(HTMLElement.prototype, 'focus').mockImplementation(function (this: HTMLElement) {
      const owner = this.closest<HTMLElement>('.a-popover__panel')
      if (owner) seen.push(getComputedStyle(owner).visibility)
      focus.call(this)
    })
    const wrapper = await openPopover()
    expect(seen.length).toBeGreaterThan(0)
    expect(seen).not.toContain('hidden')
    expect(panel()!.contains(document.activeElement)).toBe(true)
    wrapper.unmount()
  })

  it('focuses the panel itself when it has no controls', async () => {
    const Bare = defineComponent({
      components: { APopover },
      setup: () => ({ open: ref(false) }),
      template: `<APopover v-model:open="open" label="Info">
          <template #trigger="{ toggle, triggerProps }">
            <button id="t" v-bind="triggerProps" @click="toggle">i</button>
          </template>
          <p>Just text</p>
        </APopover>`,
    })
    const wrapper = mount(Bare, { attachTo: document.body })
    await wrapper.get('#t').trigger('click')
    await flushPromises()
    await new Promise((resolve) => requestAnimationFrame(resolve))
    expect(document.activeElement).toBe(panel())
    wrapper.unmount()
  })
})
