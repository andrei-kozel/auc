import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createPinia } from 'pinia'
import App from '../App.vue'
import { createAppI18n } from '@/shared/i18n'

describe('App', () => {
  it('renders the routed view and the toast region', async () => {
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/', component: { template: '<p>home</p>' } }],
    })
    await router.push('/')
    await router.isReady()
    const wrapper = mount(App, {
      global: { plugins: [router, createPinia(), createAppI18n('en')] },
    })
    expect(wrapper.text()).toContain('home')
    expect(wrapper.find('[role="status"][aria-live="polite"]').exists()).toBe(true)
    expect(wrapper.find('section[aria-label="Notifications"]').exists()).toBe(true)
  })
})
