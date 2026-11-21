import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import ASegmented from '../ASegmented.vue'

const options = [
  { value: 'normal', label: 'Normal' },
  { value: 'dropout', label: 'Dropout', disabled: true },
  { value: 'battle', label: 'Battle Royale' },
]

describe('ASegmented', () => {
  it('is a radio group with one tab stop and arrow-key selection that skips disabled', async () => {
    const wrapper = mount(ASegmented, {
      attachTo: document.body,
      props: {
        options,
        label: 'Wheel format',
        modelValue: 'normal',
        'onUpdate:modelValue': (v: string) => wrapper.setProps({ modelValue: v }),
      },
    })
    const radios = wrapper.findAll('[role="radio"]')
    expect(radios.map((r) => r.attributes('tabindex'))).toEqual(['0', '-1', '-1'])
    await radios[0]!.trigger('keydown', { key: 'ArrowRight' })
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual(['battle'])
    expect(wrapper.findAll('[role="radio"]')[2]!.attributes('aria-checked')).toBe('true')
    wrapper.unmount()
  })
})
