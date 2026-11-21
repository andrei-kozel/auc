import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import ACheckbox from '../ACheckbox.vue'

describe('ACheckbox', () => {
  it('toggles v-model', async () => {
    const wrapper = mount(ACheckbox, { props: { label: 'Undo dependent', modelValue: false } })
    await wrapper.get('input').setValue(true)
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual([true])
  })

  it('sets the indeterminate DOM property', async () => {
    const wrapper = mount(ACheckbox, { props: { label: 'Some', indeterminate: true } })
    await wrapper.vm.$nextTick()
    expect((wrapper.get('input').element as HTMLInputElement).indeterminate).toBe(true)
  })
})
