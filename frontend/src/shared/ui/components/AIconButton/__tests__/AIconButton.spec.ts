import { afterEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import AIconButton from '../AIconButton.vue'

afterEach(() => {
  document.body.innerHTML = ''
})

describe('AIconButton', () => {
  it('emits click when active', async () => {
    const wrapper = mount(AIconButton, { props: { icon: 'plus', label: 'Add' } })
    await wrapper.get('button').trigger('click')
    expect(wrapper.emitted('click')).toHaveLength(1)
  })

  it('a soft-disabled submit button stays focusable but neither clicks nor submits', async () => {
    let submits = 0
    const Form = defineComponent(
      () => () =>
        h('form', { onSubmit: (e: Event) => (e.preventDefault(), (submits += 1)) }, [
          h(AIconButton, { icon: 'check', label: 'Save', type: 'submit', softDisabled: true }),
        ]),
    )
    const wrapper = mount(Form, { attachTo: document.body })
    const button = wrapper.get('button')
    expect(button.attributes('disabled')).toBeUndefined()
    expect(button.attributes('aria-disabled')).toBe('true')
    ;(button.element as HTMLButtonElement).click()
    expect(submits).toBe(0)
    expect(wrapper.findComponent(AIconButton).emitted('click')).toBeUndefined()
    wrapper.unmount()
  })
})
