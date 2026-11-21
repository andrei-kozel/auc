import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { lastOf } from '@/__tests__/fetchMock'
import { cleanup, commands, mountBoard } from './boardHarness'
import { bid, lot, state } from '../__fixtures__/builders'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  useToast().clearAll()
})

const board = (message: string) =>
  state({
    seq: 5,
    lots: [lot('a', 1, 'Game A', [bid('b1', 10)]), lot('b', 2, 'Game B'), lot('c', 15, 'Hades II')],
    pending: [
      bid('q1', 100, { nickname: 'kira_m', participantId: 'p-k', message, fromQueue: true }),
    ],
  })

function one<T extends Element = HTMLElement>(selector: string): T | null {
  return document.querySelector<T>(selector)
}

function all<T extends Element = HTMLElement>(selector: string): T[] {
  return [...document.querySelectorAll<T>(selector)]
}

function setInput(input: HTMLInputElement | HTMLSelectElement, value: string) {
  input.value = value
  input.dispatchEvent(new Event(input instanceof HTMLSelectElement ? 'change' : 'input'))
}

async function openSplit(message: string) {
  const mounted = await mountBoard({ state: board(message) })
  await mounted.wrapper.get('[data-test="bid-split"]').trigger('click')
  await flushPromises()
  return mounted
}

describe('SplitBidDialog', () => {
  it('prefills rows from the message and applies the split', async () => {
    const { api } = await openSplit('30 Game A, 70 Game B')
    expect(one('[data-test="split-total"]')?.textContent).toBe('100')
    expect(all('[data-test="split-row"]')).toHaveLength(2)
    expect(one('[data-test="split-why"]')?.textContent?.trim()).toBe(
      'Ready to split 100 pts into 2 lots.',
    )
    one('[data-test="split-apply"]')?.click()
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      {
        type: 'queue.split',
        payload: {
          bidId: 'q1',
          parts: [
            { lotId: 'a', amount: 30 },
            { lotId: 'b', amount: 70 },
          ],
        },
      },
    ])
  })

  it('keeps Apply disabled until the rows add up', async () => {
    const { api } = await openSplit('30 Game A, 60 Game B')
    const apply = one<HTMLButtonElement>('[data-test="split-apply"]')!
    expect(apply.disabled).toBe(true)
    expect(one('[data-test="split-why"]')?.textContent).toContain('Rows must add up to 100 pts.')
    expect(one('[data-test="split-remaining"]')?.textContent).toContain('10 of 100 pts')
    const inputs = all<HTMLInputElement>('[data-test="split-row"] input')
    setInput(inputs[1]!, '70')
    await flushPromises()
    expect(apply.disabled).toBe(false)
    apply.click()
    await flushPromises()
    expect(commands(api.requests)[0]?.payload).toMatchObject({
      parts: [{ amount: 30 }, { amount: 70 }],
    })
  })

  it('needs a lot on every row; percent mode converts with Σ = bid', async () => {
    const { api } = await openSplit('Game A / Silksong')
    const apply = one<HTMLButtonElement>('[data-test="split-apply"]')!
    expect(apply.disabled).toBe(true)
    expect(one('[data-test="split-why"]')?.textContent).toContain('Pick a lot for every row.')
    const selects = all<HTMLSelectElement>('[data-test="split-row"] select')
    setInput(selects[1]!, 'c')
    await flushPromises()
    const percent = all('[role="radio"]').find((r) => r.textContent?.trim() === '%')!
    percent.click()
    await flushPromises()
    const inputs = all<HTMLInputElement>('[data-test="split-row"] input')
    expect(inputs.map((i) => i.value)).toEqual(['50', '50'])
    setInput(inputs[0]!, '25')
    setInput(inputs[1]!, '75')
    await flushPromises()
    apply.click()
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      {
        type: 'queue.split',
        payload: {
          bidId: 'q1',
          parts: [
            { lotId: 'a', amount: 25 },
            { lotId: 'c', amount: 75 },
          ],
        },
      },
    ])
  })

  it('splits by lot number', async () => {
    await openSplit('50 #15, 50 #1')
    const selects = all<HTMLSelectElement>('[data-test="split-row"] select')
    expect(selects.map((s) => s.value)).toEqual(['c', 'a'])
    expect(one<HTMLButtonElement>('[data-test="split-apply"]')!.disabled).toBe(false)
  })

  it('closes with a notice when the bid is placed or deleted elsewhere', async () => {
    const { fake } = await openSplit('30 Game A, 70 Game B')
    expect(all('[data-test="split-row"]')).toHaveLength(2)
    fake.events('auc-1', [
      {
        seq: 6,
        type: 'BidRemoved',
        at: '',
        actor: { kind: 'streamer' },
        ops: [{ op: 'bid.remove', bidId: 'q1' }],
      },
    ])
    await flushPromises()
    expect(all('[data-test="split-row"]')).toHaveLength(0)
    expect(lastOf(useToast().toasts)?.message).toBe('This bid was placed or deleted elsewhere.')
  })
})
