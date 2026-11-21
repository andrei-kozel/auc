import { describe, expect, it } from 'vitest'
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
})
