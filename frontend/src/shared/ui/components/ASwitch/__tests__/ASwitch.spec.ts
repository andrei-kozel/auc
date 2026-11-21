import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import ASwitch from '../ASwitch.vue'

describe('ASwitch', () => {
  it('is a labelled switch that toggles on click', async () => {
    const wrapper = mount(ASwitch, {
      props: {
        label: 'Auto-add',
        modelValue: false,
        'onUpdate:modelValue': (v: boolean) => wrapper.setProps({ modelValue: v }),
      },
    })
    const button = wrapper.get('[role="switch"]')
    expect(button.attributes('aria-checked')).toBe('false')
    const labelId = button.attributes('aria-labelledby')
    expect(wrapper.get(`#${labelId}`).text()).toBe('Auto-add')
    await button.trigger('click')
    expect(wrapper.get('[role="switch"]').attributes('aria-checked')).toBe('true')
  })

  it('ignores clicks when disabled', async () => {
    const wrapper = mount(ASwitch, { props: { label: 'x', disabled: true } })
    await wrapper.get('.a-switch__label').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
  })

  it('toggles from a click anywhere on its label or description', async () => {
    const wrapper = mount(ASwitch, { props: { label: 'Pin', description: 'Keep on top' } })
    await wrapper.get('.a-switch__label').trigger('click')
    await wrapper.get('.a-switch__description').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([[true], [false]])
  })
})
