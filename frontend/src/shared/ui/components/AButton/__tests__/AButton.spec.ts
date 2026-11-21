import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import AButton from '../AButton.vue'

describe('AButton', () => {
  it('renders a type="button" by default and emits click', async () => {
    const wrapper = mount(AButton, { slots: { default: 'Save' } })
    const button = wrapper.get('button')
    expect(button.attributes('type')).toBe('button')
    await button.trigger('click')
    expect(wrapper.emitted('click')).toHaveLength(1)
  })

  it('does not emit click while loading and marks itself busy', async () => {
    const wrapper = mount(AButton, { props: { loading: true }, slots: { default: 'Save' } })
    await wrapper.get('button').trigger('click')
    expect(wrapper.emitted('click')).toBeUndefined()
    expect(wrapper.get('button').attributes('aria-busy')).toBe('true')
  })

  it('soft-disabled stays focusable (no disabled attribute) but blocks clicks', async () => {
    const wrapper = mount(AButton, { props: { softDisabled: true }, slots: { default: 'Spin' } })
    const button = wrapper.get('button')
    expect(button.attributes('disabled')).toBeUndefined()
    expect(button.attributes('aria-disabled')).toBe('true')
    await button.trigger('click')
    expect(wrapper.emitted('click')).toBeUndefined()
  })

  it('uses the native disabled attribute when disabled', () => {
    const wrapper = mount(AButton, { props: { disabled: true } })
    expect(wrapper.get('button').attributes('disabled')).toBeDefined()
  })

  it('renders a link when href is set', () => {
    const wrapper = mount(AButton, { props: { href: '/docs' }, slots: { default: 'Docs' } })
    expect(wrapper.get('a').attributes('href')).toBe('/docs')
  })
})
