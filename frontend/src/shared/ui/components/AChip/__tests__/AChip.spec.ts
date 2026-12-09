import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import AChip from '../AChip.vue'

describe('AChip', () => {
  it('is static without pressed', () => {
    const wrapper = mount(AChip, { props: { type: 'games' }, slots: { default: 'Games' } })
    expect(wrapper.find('button').exists()).toBe(false)
  })

  it('toggles when pressed is set, and emits remove', async () => {
    const wrapper = mount(AChip, {
      props: { pressed: false, removeLabel: 'Remove Games' },
      slots: { default: 'Games' },
    })
    const toggle = wrapper.get('[aria-pressed]')
    expect(toggle.attributes('aria-pressed')).toBe('false')
    await toggle.trigger('click')
    expect(wrapper.emitted('toggle')?.[0]).toEqual([true])
    await wrapper.get('[aria-label="Remove Games"]').trigger('click')
    expect(wrapper.emitted('remove')).toHaveLength(1)
  })

  it('marks only chips with buttons as touch targets (44 px on touch screens)', () => {
    const chip = (props: Record<string, unknown>) =>
      mount(AChip, { props, slots: { default: 'Games' } }).classes()
    expect(chip({ type: 'games' })).not.toContain('a-chip--interactive')
    expect(chip({ pressed: false })).toContain('a-chip--interactive')
    expect(chip({ removeLabel: 'Remove Games' })).toContain('a-chip--interactive')
  })
})
