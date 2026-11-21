import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import AInput from '../AInput.vue'

describe('AInput', () => {
  it('links the label to the input and updates v-model', async () => {
    const wrapper = mount(AInput, {
      props: { label: 'Auction name', modelValue: '', 'onUpdate:modelValue': () => {} },
    })
    const input = wrapper.get('input')
    expect(wrapper.get('label').attributes('for')).toBe(input.attributes('id'))
    await input.setValue('Friday')
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual(['Friday'])
  })

  it('marks errors as invalid and describes the input with the message', () => {
    const wrapper = mount(AInput, {
      props: { label: 'Amount', error: 'Amount must be above 0', hint: 'Points' },
    })
    const input = wrapper.get('input')
    expect(input.attributes('aria-invalid')).toBe('true')
    const ids = input.attributes('aria-describedby')?.split(' ') ?? []
    expect(ids).toHaveLength(2)
    expect(wrapper.get(`#${ids[0]}`).text()).toBe('Amount must be above 0')
  })

  it('forwards extra attributes to the native input', () => {
    const wrapper = mount(AInput, { props: { label: 'Amount' }, attrs: { inputmode: 'numeric' } })
    expect(wrapper.get('input').attributes('inputmode')).toBe('numeric')
  })
})
