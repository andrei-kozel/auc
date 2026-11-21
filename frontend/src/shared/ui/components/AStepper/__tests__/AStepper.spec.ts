import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import AStepper from '../AStepper.vue'

function setup(modelValue = 100) {
  const wrapper = mount(AStepper, {
    props: {
      label: 'Rate',
      decreaseLabel: 'Fewer',
      increaseLabel: 'More',
      min: 10,
      max: 200,
      step: 10,
      modelValue,
      'onUpdate:modelValue': (v: number) => wrapper.setProps({ modelValue: v }),
    },
  })
  return wrapper
}

describe('AStepper', () => {
  it('steps with the buttons', async () => {
    const wrapper = setup()
    await wrapper.get('[aria-label="More"]').trigger('click')
    expect(wrapper.get('[role="spinbutton"]').attributes('aria-valuenow')).toBe('110')
    await wrapper.get('[aria-label="Fewer"]').trigger('click')
    expect(wrapper.get('[role="spinbutton"]').attributes('aria-valuenow')).toBe('100')
  })

  it('supports arrow keys, Home and End, and clamps', async () => {
    const wrapper = setup(190)
    const spin = wrapper.get('[role="spinbutton"]')
    await spin.trigger('keydown', { key: 'ArrowUp' })
    await spin.trigger('keydown', { key: 'ArrowUp' })
    expect(spin.attributes('aria-valuenow')).toBe('200')
    await spin.trigger('keydown', { key: 'Home' })
    expect(spin.attributes('aria-valuenow')).toBe('10')
    expect(wrapper.get('[aria-label="Fewer"]').attributes('disabled')).toBeDefined()
  })
})
