import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import ATimer from '../ATimer.vue'
import { formatDuration } from '../formatDuration'

describe('formatDuration', () => {
  it.each([
    [0, '0:00'],
    [9, '0:09'],
    [767, '12:47'],
    [3725, '1:02:05'],
    [-5, '0:00'],
    [59.9, '0:59'],
  ])('%s → %s', (input, expected) => {
    expect(formatDuration(input)).toBe(expected)
  })
})

describe('ATimer', () => {
  it('is a button that emits edit when editable', async () => {
    const wrapper = mount(ATimer, { props: { seconds: 767, editable: true, label: 'Time left' } })
    expect(wrapper.element.tagName).toBe('BUTTON')
    await wrapper.trigger('click')
    expect(wrapper.emitted('edit')).toHaveLength(1)
    expect(wrapper.get('time').attributes('datetime')).toBe('PT767S')
  })
})
