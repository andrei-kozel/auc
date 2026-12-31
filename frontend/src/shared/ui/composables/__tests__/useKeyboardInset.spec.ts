import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import AModal from '../../components/AModal/AModal.vue'

/** An iPhone's view: the page keeps its 659 px, the keyboard takes its part of `height`. */
class View extends EventTarget {
  height = 659
  offsetTop = 0
  scale = 1
}

const setup = async (view: View) => {
  vi.stubGlobal('visualViewport', view)
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(
    new DOMRect(0, 0, 390, 659),
  )
  const wrapper = mount(AModal, {
    props: { open: true, title: 'New auction', description: 'What viewers bid on.' },
    slots: { default: '<input id="name" />', footer: '<button>Create</button>' },
    attachTo: document.body,
  })
  await nextTick()
  await nextTick()
  const change = async (to: Partial<View>, event = 'resize') => {
    Object.assign(view, to)
    view.dispatchEvent(new Event(event))
    await nextTick()
  }
  const layer = () => document.querySelector<HTMLElement>('.a-modal')
  return { wrapper, change, layer }
}

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})

describe('useKeyboardInset', () => {
  it('keeps a dialog in what the keyboard leaves in view, and the field with it', async () => {
    const scrolled = vi.fn<() => void>()
    HTMLElement.prototype.scrollIntoView = scrolled
    const { wrapper, change, layer } = await setup(new View())
    expect(layer()?.style.paddingBottom).toBe('')

    await change({ height: 320 })
    expect(layer()?.style.paddingBottom).toBe('339px')
    expect(layer()?.classList).toContain('a-modal--keyboard')
    expect(scrolled).toHaveBeenCalled()

    // Safari slid the page up under the keyboard.
    await change({ offsetTop: 100 }, 'scroll')
    expect(layer()?.style.paddingTop).toBe('100px')
    expect(layer()?.style.paddingBottom).toBe('239px')

    // The keyboard is gone; iOS can leave the offset behind.
    await change({ height: 659, offsetTop: 24 })
    expect(layer()?.style.paddingTop).toBe('')
    expect(layer()?.style.paddingBottom).toBe('')
    wrapper.unmount()
  })

  it('does not take a toolbar or a pinch zoom for a keyboard', async () => {
    const { wrapper, change, layer } = await setup(new View())
    await change({ height: 600 })
    expect(layer()?.style.paddingBottom).toBe('')
    await change({ height: 330, scale: 2 })
    expect(layer()?.style.paddingBottom).toBe('')
    wrapper.unmount()
  })

  it('stops listening when the dialog closes', async () => {
    const view = new View()
    const removed = vi.spyOn(view, 'removeEventListener')
    const { wrapper } = await setup(view)
    await wrapper.setProps({ open: false })
    await vi.waitFor(() => expect(removed).toHaveBeenCalledWith('resize', expect.any(Function)))
    wrapper.unmount()
  })
})
