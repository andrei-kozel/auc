import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import ALogo from '../ALogo.vue'

describe('ALogo', () => {
  it('shows the wordmark and hides the mark from assistive tech', () => {
    const wrapper = mount(ALogo, { props: { label: 'auc', size: 'lg' } })
    expect(wrapper.text()).toBe('auc')
    expect(wrapper.get('svg').attributes('aria-hidden')).toBe('true')
    expect(wrapper.classes()).toContain('a-logo--lg')
  })
})
