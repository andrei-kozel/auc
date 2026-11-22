import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import CenterImage from '../components/CenterImage.vue'

describe('CenterImage', () => {
  it('renders an https address whatever the scheme case (QA BUG-04)', () => {
    for (const url of ['https://cdn.example.com/a.png', 'HTTPS://cdn.example.com/a.png']) {
      const wrapper = mount(CenterImage, { props: { image: { kind: 'url', url } } })
      expect(wrapper.find('img').attributes('src')).toBe(url)
      wrapper.unmount()
    }
  })

  it('never renders a non-https address; shows the logo instead', () => {
    const wrapper = mount(CenterImage, {
      props: { image: { kind: 'url', url: 'http://cdn.example.com/a.png' } },
    })
    expect(wrapper.find('img').exists()).toBe(false)
    expect(wrapper.attributes('data-state')).toBe('logo')
  })

  it('never renders an address the server would refuse (M3 review L22)', () => {
    for (const url of ['https://@cdn.example.com/a.png', 'https://cdn.example.com/\u202ea.png']) {
      const wrapper = mount(CenterImage, { props: { image: { kind: 'url', url } } })
      expect(wrapper.find('img').exists()).toBe(false)
      expect(wrapper.attributes('data-state')).toBe('logo')
      wrapper.unmount()
    }
  })

  describe('falls back to the logo', () => {
    afterEach(() => vi.useRealTimers())
    const image = { kind: 'url' as const, url: 'https://cdn.example.com/a.png' }

    it('when the image fails to load, and says so once', async () => {
      const wrapper = mount(CenterImage, { props: { image } })
      await wrapper.find('img').trigger('error')
      expect(wrapper.find('img').exists()).toBe(false)
      expect(wrapper.attributes('data-state')).toBe('logo')
      expect(wrapper.emitted('failed')).toHaveLength(1)
    })

    it('when the image does not load within the timeout', async () => {
      vi.useFakeTimers()
      const wrapper = mount(CenterImage, { props: { image, timeoutMs: 5000 } })
      vi.advanceTimersByTime(4999)
      await wrapper.vm.$nextTick()
      expect(wrapper.find('img').exists()).toBe(true)
      vi.advanceTimersByTime(1)
      await wrapper.vm.$nextTick()
      expect(wrapper.find('img').exists()).toBe(false)
      expect(wrapper.emitted('failed')).toHaveLength(1)
    })

    it('not once the image has loaded', async () => {
      vi.useFakeTimers()
      const wrapper = mount(CenterImage, { props: { image } })
      await wrapper.find('img').trigger('load')
      vi.advanceTimersByTime(10_000)
      await wrapper.vm.$nextTick()
      expect(wrapper.find('img').exists()).toBe(true)
      expect(wrapper.emitted('loaded')).toHaveLength(1)
      expect(wrapper.emitted('failed')).toBeUndefined()
    })
  })
})
