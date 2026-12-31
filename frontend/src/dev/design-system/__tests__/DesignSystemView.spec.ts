import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import DesignSystemView from '../DesignSystemView.vue'

afterEach(() => {
  document.body.innerHTML = ''
})

describe('DesignSystemView', () => {
  it('renders both theme scopes without Vue warnings', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/:any(.*)', component: DesignSystemView }],
    })
    const wrapper = mount(DesignSystemView, {
      attachTo: document.body,
      global: { plugins: [router] },
    })
    await flushPromises()
    expect(wrapper.find('[data-theme="dark"]').exists()).toBe(true)
    expect(wrapper.find('[data-theme="light"]').exists()).toBe(true)
    expect(wrapper.findAll('.a-button').length).toBeGreaterThan(10)
    expect(warn.mock.calls.map((c) => String(c[0]))).toEqual([])
    warn.mockRestore()
    wrapper.unmount()
  })
})
