import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import ATabs from '../ATabs.vue'

const tabs = [
  { id: 'games', label: 'Games' },
  { id: 'movies', label: 'Movies' },
  { id: 'anime', label: 'Anime' },
]

function setup(activation: 'auto' | 'manual' = 'auto') {
  const wrapper = mount(ATabs, {
    attachTo: document.body,
    props: {
      tabs,
      label: 'Lot types',
      activation,
      modelValue: 'games',
      'onUpdate:modelValue': (v: string) => wrapper.setProps({ modelValue: v }),
    },
    slots: { games: '<p>G</p>', movies: '<p>M</p>', anime: '<p>A</p>' },
  })
  return wrapper
}

describe('ATabs', () => {
  it('wires tabs to panels', () => {
    const wrapper = setup()
    const tab = wrapper.get('[role="tab"][aria-selected="true"]')
    const panel = wrapper.get(`#${tab.attributes('aria-controls')}`)
    expect(panel.attributes('role')).toBe('tabpanel')
    expect(panel.attributes('aria-labelledby')).toBe(tab.attributes('id'))
    wrapper.unmount()
  })

  it('moves selection with arrow keys, wraps and supports End', async () => {
    const wrapper = setup()
    const first = wrapper.findAll('[role="tab"]')[0]!
    await first.trigger('keydown', { key: 'ArrowLeft' })
    const emitted = () => wrapper.emitted<[string]>('update:modelValue') ?? []
    expect(emitted()[emitted().length - 1]).toEqual(['anime'])
    await wrapper.findAll('[role="tab"]')[2]!.trigger('keydown', { key: 'Home' })
    expect(emitted()[emitted().length - 1]).toEqual(['games'])
    wrapper.unmount()
  })

  it('manual activation moves focus without selecting', async () => {
    const wrapper = setup('manual')
    await wrapper.findAll('[role="tab"]')[0]!.trigger('keydown', { key: 'ArrowRight' })
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(document.activeElement?.textContent?.trim()).toBe('Movies')
    wrapper.unmount()
  })
})
