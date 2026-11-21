import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'
import APopover from '../APopover.vue'

const Host = defineComponent({
  components: { APopover },
  setup: () => ({ open: ref(false) }),
  template: `
    <div>
      <APopover v-model:open="open" label="Contributors">
        <template #trigger="{ toggle, triggerProps }">
          <button id="trigger" v-bind="triggerProps" @click="toggle">by kira +4</button>
        </template>
        <p>5 contributors</p>
      </APopover>
      <button id="outside">outside</button>
    </div>`,
})

afterEach(() => {
  document.body.innerHTML = ''
})

describe('APopover', () => {
  it('toggles with aria-expanded and focuses the panel', async () => {
    const wrapper = mount(Host, { attachTo: document.body })
    const trigger = wrapper.get('#trigger')
    expect(trigger.attributes('aria-expanded')).toBe('false')
    await trigger.trigger('click')
    await flushPromises()
    expect(trigger.attributes('aria-expanded')).toBe('true')
    const panel = wrapper.get('[role="dialog"]')
    expect(panel.attributes('id')).toBe(trigger.attributes('aria-controls'))
    expect(document.activeElement).toBe(panel.element)
    wrapper.unmount()
  })

  it('closes on Escape and returns focus to the trigger', async () => {
    const wrapper = mount(Host, { attachTo: document.body })
    await wrapper.get('#trigger').trigger('click')
    await flushPromises()
    await wrapper.get('[role="dialog"]').trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('[role="dialog"]').exists()).toBe(false)
    expect(document.activeElement).toBe(wrapper.get('#trigger').element)
    wrapper.unmount()
  })

  it('closes on outside pointerdown', async () => {
    const wrapper = mount(Host, { attachTo: document.body })
    await wrapper.get('#trigger').trigger('click')
    await flushPromises()
    document.getElementById('outside')!.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await flushPromises()
    expect(wrapper.find('[role="dialog"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
