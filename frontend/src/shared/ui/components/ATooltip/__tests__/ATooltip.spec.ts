import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import ATooltip from '../ATooltip.vue'

const slot = `<template #default="{ describedBy }"><button :aria-describedby="describedBy">Spin</button></template>`

beforeEach(() => vi.useFakeTimers())
afterEach(() => {
  vi.useRealTimers()
  document.body.innerHTML = ''
})

describe('ATooltip', () => {
  it('describes the trigger and shows on focus, hides on Escape', async () => {
    const wrapper = mount(ATooltip, {
      attachTo: document.body,
      props: { text: 'Needs Pick winner' },
      slots: { default: slot },
    })
    const button = wrapper.get('button')
    const tip = wrapper.get('[role="tooltip"]')
    expect(button.attributes('aria-describedby')).toBe(tip.attributes('id'))
    expect(tip.isVisible()).toBe(false)
    await button.trigger('focusin')
    expect(tip.isVisible()).toBe(true)
    await button.trigger('keydown', { key: 'Escape' })
    expect(tip.isVisible()).toBe(false)
  })

  it('waits for the delay on hover', async () => {
    const wrapper = mount(ATooltip, {
      attachTo: document.body,
      props: { text: 'Hi', delay: 300 },
      slots: { default: slot },
    })
    await wrapper.trigger('mouseenter')
    expect(wrapper.get('[role="tooltip"]').isVisible()).toBe(false)
    vi.advanceTimersByTime(300)
    await wrapper.vm.$nextTick()
    expect(wrapper.get('[role="tooltip"]').isVisible()).toBe(true)
    await wrapper.trigger('mouseleave')
    expect(wrapper.get('[role="tooltip"]').isVisible()).toBe(false)
  })
})
