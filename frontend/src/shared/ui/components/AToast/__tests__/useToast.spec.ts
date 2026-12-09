import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { setModalOpen } from '../../../composables/openModals'
import AToastRegion from '../AToastRegion.vue'
import { useToast } from '../useToast'

beforeEach(() => vi.useFakeTimers())
afterEach(() => {
  useToast().clearAll()
  vi.useRealTimers()
})

describe('useToast', () => {
  it('auto-dismisses after the duration', () => {
    const { show, toasts } = useToast()
    show({ message: 'Saved', duration: 1000 })
    expect(toasts).toHaveLength(1)
    vi.advanceTimersByTime(1000)
    expect(toasts).toHaveLength(0)
  })

  it('keeps at most three toasts', () => {
    const { show, toasts } = useToast()
    for (const m of ['a', 'b', 'c', 'd']) show({ message: m })
    expect(toasts.map((t) => t.message)).toEqual(['b', 'c', 'd'])
  })

  it('pauses while hovered and resumes after', () => {
    const { show, pause, resume, toasts } = useToast()
    const id = show({ message: 'Hover me', duration: 1000 })
    pause(id)
    vi.advanceTimersByTime(5000)
    expect(toasts).toHaveLength(1)
    resume(id)
    vi.advanceTimersByTime(1000)
    expect(toasts).toHaveLength(0)
  })
})

describe('AToastRegion', () => {
  it('runs the action and dismisses; errors go to the alert region', async () => {
    const onAction = vi.fn<() => void>()
    const wrapper = mount(AToastRegion)
    const { show } = useToast()
    show({ message: 'Added 1 500 pts', actionLabel: 'Undo', onAction })
    show({ message: 'Failed', tone: 'danger' })
    await wrapper.vm.$nextTick()
    expect(wrapper.get('[role="alert"]').text()).toContain('Failed')
    expect(wrapper.get('[role="status"]').text()).toContain('Added 1 500 pts')
    await wrapper.get('[role="status"] button').trigger('click')
    expect(onAction).toHaveBeenCalledOnce()
    expect(useToast().toasts.map((t) => t.message)).toEqual(['Failed'])
  })

  it('keeps a focused toast paused when the pointer leaves it (nit)', async () => {
    const wrapper = mount(AToastRegion, { attachTo: document.body })
    const { show, toasts } = useToast()
    show({ message: 'Cleared', actionLabel: 'Undo', duration: 1000 })
    await wrapper.vm.$nextTick()
    const toast = wrapper.find('.a-toast')
    await toast.trigger('pointerenter', { pointerType: 'mouse' })
    await toast.trigger('focusin')
    await toast.trigger('pointerleave', { pointerType: 'mouse' })
    vi.advanceTimersByTime(5000)
    expect(toasts).toHaveLength(1)
    await toast.trigger('focusout')
    vi.advanceTimersByTime(5000)
    expect(toasts).toHaveLength(0)
    wrapper.unmount()
  })

  it('does not pause on a touch, which never sends a matching leave', async () => {
    const wrapper = mount(AToastRegion, { attachTo: document.body })
    const { show, toasts } = useToast()
    show({ message: 'Undone', duration: 1000 })
    await wrapper.vm.$nextTick()
    await wrapper.find('.a-toast').trigger('pointerenter', { pointerType: 'touch' })
    vi.advanceTimersByTime(5000)
    expect(toasts).toHaveLength(0)
    wrapper.unmount()
  })

  it('moves clear of a side sheet that is open on its own (M4-08 QA)', async () => {
    const wrapper = mount(AToastRegion)
    const region = () => wrapper.get('[data-test="toast-region"]').classes()
    const sheet = Symbol('sheet')
    const dialog = Symbol('dialog')
    expect(region()).not.toContain('a-toast-region--sheet-open')
    // The log: a full-screen side sheet on phones, close button top right.
    setModalOpen(sheet, 'end')
    await wrapper.vm.$nextTick()
    expect(region()).toContain('a-toast-region--sheet-open')
    // A dialog over it is a bottom sheet on phones: toasts stay at the top, off its confirm button.
    setModalOpen(dialog, 'center')
    await wrapper.vm.$nextTick()
    expect(region()).not.toContain('a-toast-region--sheet-open')
    setModalOpen(dialog, undefined)
    setModalOpen(sheet, undefined)
    await wrapper.vm.$nextTick()
    expect(region()).not.toContain('a-toast-region--sheet-open')
    wrapper.unmount()
  })
})
