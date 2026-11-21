import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import ASlider from '../ASlider.vue'

describe('ASlider', () => {
  it('emits numbers and exposes the formatted value text', async () => {
    const wrapper = mount(ASlider, {
      props: {
        label: 'Rule weight',
        min: 1,
        max: 10,
        modelValue: 7,
        format: (v: number) => `${v} / 10`,
      },
    })
    const input = wrapper.get('input[type="range"]')
    expect(input.attributes('aria-valuetext')).toBe('7 / 10')
    await input.setValue('9')
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual([9])
  })
})
