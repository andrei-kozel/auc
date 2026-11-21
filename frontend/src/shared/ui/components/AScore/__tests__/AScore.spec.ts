import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import AScore from '../AScore.vue'
import { scoreBand } from '../score'

describe('scoreBand', () => {
  it('uses the design bands 1–3 reject, 4–6 review, 7–10 auto-add', () => {
    expect([1, 3, 4, 6, 7, 10].map((s) => scoreBand(s))).toEqual([
      'reject',
      'reject',
      'review',
      'review',
      'auto-add',
      'auto-add',
    ])
  })

  it('honours custom thresholds', () => {
    expect(scoreBand(7, { review: 5, autoAdd: 9 })).toBe('review')
  })
})

describe('AScore', () => {
  it('shows x/10 and the band', () => {
    const wrapper = mount(AScore, { props: { score: 9 } })
    expect(wrapper.text()).toContain('9/10')
    expect(wrapper.attributes('data-band')).toBe('auto-add')
  })
})
