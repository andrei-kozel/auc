import { expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import ABackLink from '../ABackLink.vue'

const page = { template: '<p />' }
const router = createRouter({
  history: createMemoryHistory(),
  routes: [
    { path: '/', component: page },
    { path: '/history', component: page },
  ],
})

it('is a link to a page', () => {
  const wrapper = mount(ABackLink, {
    props: { label: 'All auctions', to: '/history' },
    global: { plugins: [router] },
  })
  expect(wrapper.get('a').attributes('href')).toBe('/history')
  expect(wrapper.text()).toBe('All auctions')
})

it('is a button that asks its page to go back when it has no address', async () => {
  const wrapper = mount(ABackLink, { props: { label: 'All settings' } })
  await wrapper.get('button[type="button"]').trigger('click')
  expect(wrapper.emitted('click')).toHaveLength(1)
})

it('keeps its name when only the arrow is drawn', () => {
  const wrapper = mount(ABackLink, { props: { label: 'All streamers', iconOnly: true } })
  expect(wrapper.text()).toBe('')
  expect(wrapper.get('button').attributes('aria-label')).toBe('All streamers')
})
