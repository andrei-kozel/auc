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
})
