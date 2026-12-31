import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import AButton from '../../AButton/AButton.vue'
import AButtonRow from '../AButtonRow.vue'

/** jsdom has no layout: how the rows break is measured in e2e/buttonRows.spec.ts. */
describe('AButtonRow', () => {
  const classes = (props: InstanceType<typeof AButtonRow>['$props']) =>
    mount(AButtonRow, { props, slots: { default: '<button>One</button>' } })

  it('is one line unless asked to stack', () => {
    expect(classes({}).classes()).toEqual(['a-button-row', 'a-button-row--start'])
    expect(classes({ stack: true, align: 'end' }).classes()).toEqual([
      'a-button-row',
      'a-button-row--end',
      'a-button-row--pair',
    ])
  })

  it('takes the width from which more than two buttons share a line', () => {
    const row = classes({ stack: 420 })
    expect(row.classes()).toContain('a-button-row--stack')
    expect(row.attributes('style')).toContain('--a-button-row-line: 420px')
  })
})

describe('AButton truncate', () => {
  it('puts the label in a box of its own that can end in an ellipsis', () => {
    const button = mount(AButton, { props: { truncate: true }, slots: { default: 'To Hades II' } })
    expect(button.get('.a-button__label').text()).toBe('To Hades II')
    expect(
      mount(AButton, { slots: { default: 'Add' } })
        .find('.a-button__label')
        .exists(),
    ).toBe(false)
  })
})
