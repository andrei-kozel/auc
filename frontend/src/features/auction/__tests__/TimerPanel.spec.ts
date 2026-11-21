import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { cleanup, commands, mountBoard } from './boardHarness'
import { T0_MS, sampleState, timer } from '../__fixtures__/builders'
import { remainingMs, totalRunMs } from '../useServerClock'

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] })
  vi.setSystemTime(T0_MS)
})

afterEach(() => {
  vi.useRealTimers()
  cleanup()
  vi.unstubAllGlobals()
  useToast().clearAll()
})

describe('timer maths', () => {
  it('running: deadline minus server time; else the stored value', () => {
    expect(remainingMs({ state: 'running', endsAtMs: 10_000, remainingMs: 0 }, 4_000)).toBe(6_000)
    expect(remainingMs({ state: 'running', endsAtMs: 10_000, remainingMs: 0 }, 12_000)).toBe(0)
    expect(remainingMs({ state: 'paused', remainingMs: 5_000 }, 99_999)).toBe(5_000)
    expect(totalRunMs({ state: 'running', runMs: 1_000, runningSinceMs: 2_000 }, 5_000)).toBe(4_000)
    expect(totalRunMs({ state: 'paused', runMs: 1_000 }, 5_000)).toBe(1_000)
    // Past the deadline the run time stops growing (before TimerEnded arrives).
    expect(
      totalRunMs({ state: 'running', runMs: 1_000, runningSinceMs: 2_000, endsAtMs: 4_000 }, 9_000),
    ).toBe(3_000)
  })
})

describe('TimerPanel', () => {
  it('counts down against the server clock and shows time’s up at 0', async () => {
    const state = sampleState()
    state.timer = timer({
      state: 'running',
      endsAtMs: T0_MS + 3_000,
      runningSinceMs: T0_MS,
      runMs: 0,
      remainingMs: 0,
    })
    const { wrapper, fake } = await mountBoard({ state })
    // The fake's clock is fixed at T0; a server 1 s ahead shows one second less.
    fake.setOffset(1_000)
    vi.advanceTimersByTime(250)
    await flushPromises()
    expect(wrapper.get('[data-test="timer-digits"]').text()).toBe('0:02')
    fake.setOffset(5_000)
    vi.advanceTimersByTime(250)
    await flushPromises()
    expect(wrapper.get('[data-test="timer-digits"]').text()).toBe('0:00')
    expect(wrapper.get('[data-test="timer-status"]').text()).toBe('Time’s up')
  })

  it('sends start, pause, ±step, +2×step and reset', async () => {
    const { wrapper, api } = await mountBoard({
      settings: { timer: { ...defaultTimer(), stepMs: 30_000 } },
    })
    expect(wrapper.get('[data-test="timer-plus"]').text()).toBe('+0:30')
    expect(wrapper.get('[data-test="timer-plus2"]').text()).toBe('+1:00')
    await wrapper.get('[data-test="timer-toggle"]').trigger('click') // running → pause
    await flushPromises()
    await wrapper.get('[data-test="timer-minus"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="timer-plus"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="timer-plus2"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="timer-reset"]').trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'timer.pause', payload: {} },
      { type: 'timer.add', payload: { deltaMs: -30_000 } },
      { type: 'timer.add', payload: { deltaMs: 30_000 } },
      { type: 'timer.add', payload: { deltaMs: 60_000 } },
      { type: 'timer.reset', payload: {} },
    ])
  })

  it('click on the digits types an exact time', async () => {
    const { wrapper, api } = await mountBoard()
    await wrapper.get('[data-test="timer-digits"]').trigger('click')
    await flushPromises()
    const input = wrapper.get('[data-test="timer-edit"] input')
    await input.setValue('99:99')
    await wrapper.get('[data-test="timer-edit"]').trigger('submit')
    expect(wrapper.text()).toContain('Type a time like 1:30')
    await input.setValue('1:30')
    await wrapper.get('[data-test="timer-edit"]').trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'timer.set', payload: { remainingMs: 90_000 } },
    ])
    expect(wrapper.find('[data-test="timer-edit"]').exists()).toBe(false)
  })

  it('shows the total running time when enabled', async () => {
    const { wrapper } = await mountBoard({
      settings: { timer: { ...defaultTimer(), showTotalTime: true } },
    })
    vi.advanceTimersByTime(250)
    await flushPromises()
    expect(wrapper.get('[data-test="timer-total"]').text()).toBe('Total running time 0:00')
  })
})

function defaultTimer() {
  return {
    initialMs: 600_000,
    stepMs: 60_000,
    extendOnNewLot: { enabled: false, ms: 30_000 },
    extendOnLeaderChange: { enabled: false, ms: 30_000 },
    extendOnBid: { enabled: false, ms: 30_000 },
    skipAboveMs: 120_000,
    showTotalTime: false,
  }
}
