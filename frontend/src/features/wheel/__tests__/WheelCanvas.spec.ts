import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import WheelCanvas from '../components/WheelCanvas.vue'
import { itemsModel } from '../model'

/** A 2D context that accepts every call (jsdom has none). */
function fakeContext(): CanvasRenderingContext2D {
  const target: Record<string | symbol, unknown> = {}
  return new Proxy(target, {
    get: (t, key) =>
      key in t ? t[key] : key === 'measureText' ? () => ({ width: 0 }) : () => undefined,
    set: (t, key, value) => {
      t[key] = value
      return true
    },
  }) as unknown as CanvasRenderingContext2D
}

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('WheelCanvas', () => {
  it('redraws for a new pixel density (zoom, another screen) without a size change', () => {
    vi.useFakeTimers()
    vi.stubGlobal('requestAnimationFrame', undefined) // frames run on 16 ms timers
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(fakeContext())
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(100)
    const listeners: { query: string; listener: () => void }[] = []
    vi.stubGlobal('devicePixelRatio', 1)
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: true,
      addEventListener: (_: string, listener: () => void) => listeners.push({ query, listener }),
      removeEventListener: (_: string, listener: () => void) => {
        const i = listeners.findIndex((l) => l.listener === listener && l.query === query)
        if (i >= 0) listeners.splice(i, 1)
      },
    }))
    const wrapper = mount(WheelCanvas, {
      props: {
        model: itemsModel([{ name: 'A', amount: 1 }], 1),
        label: 'Wheel',
        missingName: '—',
      },
    })
    vi.advanceTimersByTime(20)
    const canvas = wrapper.find('canvas').element as HTMLCanvasElement
    expect(canvas.width).toBe(100)
    expect(listeners.map((l) => l.query)).toEqual(['(resolution: 1dppx)'])

    vi.stubGlobal('devicePixelRatio', 2)
    listeners[0]?.listener()
    vi.advanceTimersByTime(20)
    expect(canvas.width).toBe(200)
    expect(listeners.map((l) => l.query)).toEqual(['(resolution: 2dppx)'])

    wrapper.unmount()
    expect(listeners).toEqual([])
  })

  it('a slice that leaves the wheel at rest breaks off after its flash; never without motion', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'performance'] })
    vi.stubGlobal('requestAnimationFrame', undefined)
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(fakeContext())
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(100)
    const three = [
      { name: 'A', amount: 1 },
      { name: 'B', amount: 1 },
      { name: 'C', amount: 2 },
    ]
    const wrapper = mount(WheelCanvas, {
      props: { model: itemsModel(three, 1), label: 'Wheel', missingName: '—', motion: true },
    })
    vi.advanceTimersByTime(20)
    await wrapper.setProps({ model: itemsModel([three[0]!, three[2]!], 1) })
    vi.advanceTimersByTime(100)
    expect(wrapper.emitted('shatter')).toBeUndefined() // still flashing
    vi.advanceTimersByTime(200)
    const pieces = wrapper.emitted('shatter')?.[0]?.[0] as { a0: number; a1: number }[]
    expect(pieces).toHaveLength(1)
    // B is the second quarter of the wheel, from 12 o'clock (−90°) clockwise.
    expect(pieces[0]?.a0).toBeCloseTo(0)
    expect(pieces[0]?.a1).toBeCloseTo(Math.PI / 2)
    vi.advanceTimersByTime(2000)

    await wrapper.setProps({ motion: false, model: itemsModel([three[0]!], 1) })
    vi.advanceTimersByTime(1000)
    expect(wrapper.emitted('shatter')).toHaveLength(1)
    wrapper.unmount()
  })

  it('writes the names of several lots, and none for a single one (WH-04)', () => {
    vi.useFakeTimers()
    vi.stubGlobal('requestAnimationFrame', undefined)
    const written: string[] = []
    const ctx = fakeContext()
    ctx.fillText = (text: string) => written.push(text)
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(ctx)
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(369)
    const draw = (items: { name: string; amount: number }[], dividing = 1) => {
      written.length = 0
      const model = itemsModel(items, dividing)
      const wrapper = mount(WheelCanvas, { props: { model, label: 'Wheel', missingName: '—' } })
      vi.advanceTimersByTime(20)
      wrapper.unmount()
      return [...written]
    }
    expect(draw([{ name: 'A', amount: 1 }])).toEqual([])
    expect(draw([{ name: 'A', amount: 4 }], 4)).toEqual([])
    // C has 1 %: too thin for a name.
    expect(
      draw([
        { name: 'A', amount: 50 },
        { name: 'B', amount: 49 },
        { name: 'C', amount: 1 },
      ]),
    ).toEqual(['A', 'B'])
  })
})
