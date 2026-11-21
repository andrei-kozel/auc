import { describe, expect, it } from 'vitest'
import ConnectionBanner from '../components/ConnectionBanner.vue'
import { mountView } from '@/__tests__/mountView'
import { h } from 'vue'

function wrap(status: string) {
  return {
    render: () => h(ConnectionBanner, { status: status as never, onRetry: () => {} }),
  }
}

describe('ConnectionBanner', () => {
  it('shows nothing while connected', async () => {
    const { wrapper } = await mountView(wrap('open'), '/')
    expect(wrapper.text()).toBe('')
  })

  it('shows reconnecting with a retry button (polite status)', async () => {
    const { wrapper } = await mountView(wrap('reconnecting'), '/')
    const banner = wrapper.get('[data-test="banner-reconnecting"]')
    expect(banner.attributes('role')).toBe('status')
    expect(banner.text()).toContain('Live updates paused')
    expect(banner.find('button').text()).toBe('Retry now')
  })

  it('asks to log in again when unauthorized (alert)', async () => {
    const { wrapper } = await mountView(wrap('unauthorized'), '/', { locale: 'ru' })
    const banner = wrapper.get('[data-test="banner-unauthorized"]')
    expect(banner.attributes('role')).toBe('alert')
    expect(banner.text()).toContain('Сессия закончилась')
  })
})
