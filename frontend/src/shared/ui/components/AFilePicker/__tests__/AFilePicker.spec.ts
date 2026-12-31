import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import AFilePicker from '../AFilePicker.vue'

describe('AFilePicker', () => {
  it('opens the file dialog from its button and tells the change', async () => {
    const wrapper = mount(AFilePicker, {
      props: { label: 'Lots file', button: 'Choose a file' },
      attrs: { accept: '.json', 'data-test': 'file' },
    })
    const input = wrapper.get<HTMLInputElement>('input[type="file"]')
    expect(input.attributes()).toMatchObject({
      accept: '.json',
      'data-test': 'file',
      tabindex: '-1',
    })
    const click = vi.spyOn(input.element, 'click').mockImplementation(() => {})
    expect(wrapper.get('button').text()).toBe('Choose a file')
    await wrapper.get('button').trigger('click')
    expect(click).toHaveBeenCalledOnce()
    await input.trigger('change')
    expect(wrapper.emitted('change')).toHaveLength(1)
    await wrapper.setProps({ fileName: 'lots.json' })
    expect(wrapper.get('[role="status"]').text()).toBe('lots.json')
  })
})
