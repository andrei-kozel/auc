import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useLocalSettings } from '@/features/settings/local'
import { cleanup, mountBoard } from './boardHarness'
import { state } from '../__fixtures__/builders'

const press = (code: string) =>
  window.dispatchEvent(
    new KeyboardEvent('keydown', { code, key: code.slice(-1).toLowerCase(), altKey: true }),
  )
/** The board waits a turn before it moves the focus. */
const focused = async () => {
  await new Promise((resolve) => setTimeout(resolve))
  await flushPromises()
  return document.activeElement?.getAttribute('data-test')
}

afterEach(() => {
  useLocalSettings().setHotkey('timerToggle', 'Alt+S')
  cleanup()
  vi.unstubAllGlobals()
})

describe('shortcuts on the board (DT-21)', () => {
  it('are named in the hover titles, as they are set', async () => {
    const { wrapper } = await mountBoard()
    const title = (test: string) => wrapper.get(`[data-test="${test}"]`).attributes('title')
    // The sample timer runs.
    expect(title('timer-toggle')).toBe('Pause (Alt+S)')
    expect(title('timer-reset')).toMatch(/\(Alt\+R\)$/)
    expect(title('timer-plus')).toMatch(/\(Alt\+=\)$/)
    useLocalSettings().setHotkey('timerToggle', 'Alt+P')
    await flushPromises()
    expect(title('timer-toggle')).toBe('Pause (Alt+P)')
  })

  it('every icon button of the table and the queue says what it does on hover', async () => {
    const { wrapper } = await mountBoard()
    const buttons = wrapper.findAll('.a-icon-button')
    expect(buttons.length).toBeGreaterThan(10)
    expect(buttons.filter((b) => !b.attributes('title')).map((b) => b.html())).toEqual([])
  })

  it('Alt+Q goes to the first bid’s button, and to the form when no bid waits', async () => {
    await mountBoard({ attach: true })
    press('KeyQ')
    expect(await focused()).toBe('bid-to-lot')
    cleanup()
    await mountBoard({ attach: true, state: state() })
    press('KeyQ')
    await focused()
    expect(document.activeElement?.closest('[data-test="queue-add-form"]')).not.toBeNull()
  })
})
