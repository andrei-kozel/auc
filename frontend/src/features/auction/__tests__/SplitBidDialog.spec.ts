import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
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

const board = (message: string, amount = 100) =>
  state({
    seq: 5,
    lots: [lot('a', 1, 'Game A', [bid('b1', 10)]), lot('b', 2, 'Game B'), lot('c', 15, 'Hades II')],
    pending: [
      bid('q1', amount, { nickname: 'kira_m', participantId: 'p-k', message, fromQueue: true }),
    ],
  })

const hidden = {
  display: {
    showChances: true,
    hideAmounts: true,
    pinning: true,
    queueSort: 'oldest' as const,
    lotSort: 'amount' as const,
  },
}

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

async function openSplit(
  message: string,
  options: { amount?: number; settings?: typeof hidden } = {},
) {
  const mounted = await mountBoard({
    state: board(message, options.amount),
    settings: options.settings,
  })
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

  it('converts a complete split to percentages that add up to 100 (M30)', async () => {
    const { api } = await openSplit('100 Game A, 100 Game B, 100 Hades II', { amount: 300 })
    const apply = one<HTMLButtonElement>('[data-test="split-apply"]')!
    expect(apply.disabled).toBe(false)
    all('[role="radio"]')
      .find((r) => r.textContent?.trim() === '%')!
      .click()
    await flushPromises()
    const inputs = all<HTMLInputElement>('[data-test="split-row"] input')
    expect(inputs.map((i) => i.value)).toEqual(['33.34', '33.33', '33.33'])
    expect(apply.disabled).toBe(false)
    apply.click()
    await flushPromises()
    expect(commands(api.requests)[0]?.payload).toMatchObject({
      parts: [{ amount: 100 }, { amount: 100 }, { amount: 100 }],
    })
  })

  it('accepts percentages typed with a % sign (M30)', async () => {
    const { api } = await openSplit('Game A / Game B')
    all('[role="radio"]')
      .find((r) => r.textContent?.trim() === '%')!
      .click()
    await flushPromises()
    const inputs = all<HTMLInputElement>('[data-test="split-row"] input')
    setInput(inputs[0]!, '40%')
    setInput(inputs[1]!, '60 %')
    await flushPromises()
    one<HTMLButtonElement>('[data-test="split-apply"]')!.click()
    await flushPromises()
    expect(commands(api.requests)[0]?.payload).toMatchObject({
      parts: [{ amount: 40 }, { amount: 60 }],
    })
  })

  it('wraps each row in a narrow sheet: lot on its own line (M4-08 QA)', () => {
    // jsdom has no layout or container queries: check the rule (measured at 360 px in Chromium).
    const source = readFileSync(resolve(__dirname, '../components/SplitBidDialog.vue'), 'utf8')
    expect(source).toMatch(/\.split \{[^}]*container: split \/ inline-size;/)
    const narrow = /@container split \(max-width: 479px\) \{([\s\S]*?)\n\}/.exec(source)?.[1] ?? ''
    expect(narrow).toMatch(/\.split__row \{[^}]*flex-wrap: wrap;/)
    expect(narrow).toMatch(/\.split__row-lot \{[^}]*flex: 1 1 100%;/)
    expect(narrow).toMatch(/\.split__row-value \{[^}]*min-width: 0;/)
  })

  describe('with amounts hidden (H9)', () => {
    it('works in percent only and never prefills points', async () => {
      await openSplit('30 Game A, 70 Game B', { settings: hidden })
      const radios = all<HTMLButtonElement>('[role="radio"]')
      const points = radios.find((r) => r.textContent?.trim() === 'Points')!
      const percent = radios.find((r) => r.textContent?.trim() === '%')!
      expect(percent.getAttribute('aria-checked')).toBe('true')
      expect(points.disabled).toBe(true)
      points.click()
      await flushPromises()
      expect(percent.getAttribute('aria-checked')).toBe('true')
      // The rows keep their lots; values from written points would reveal the bid amount.
      expect(all<HTMLSelectElement>('[data-test="split-row"] select').map((s) => s.value)).toEqual([
        'a',
        'b',
      ])
      expect(all<HTMLInputElement>('[data-test="split-row"] input').map((i) => i.value)).toEqual([
        '',
        '',
      ])
      expect(one('[data-test="split-total"]')?.textContent).not.toContain('100')
    })

    it('prefills even percentages and hides every share of the bid', async () => {
      const { api } = await openSplit('Game A / Game B / Hades II', { amount: 7, settings: hidden })
      const inputs = all<HTMLInputElement>('[data-test="split-row"] input')
      expect(inputs.map((i) => i.value)).toEqual(['33.34', '33.33', '33.33'])
      expect(all('.split__share').map((s) => s.textContent?.trim())).toEqual(['—', '—', '—'])
      const progress = one('[role="progressbar"]')!
      expect(progress.getAttribute('aria-valuemax')).toBe('100')
      expect(progress.getAttribute('aria-valuenow')).toBe('100')
      const text = document.body.textContent ?? ''
      expect(text).not.toMatch(/\b7 pts\b/)
      one<HTMLButtonElement>('[data-test="split-apply"]')!.click()
      await flushPromises()
      expect(commands(api.requests)[0]?.payload).toMatchObject({
        parts: [{ amount: 3 }, { amount: 2 }, { amount: 2 }],
      })
    })

    it('drives the progress bar from typed percentages; a too-small row says so neutrally (review)', async () => {
      await openSplit('Game A / Game B', { amount: 7, settings: hidden })
      const inputs = all<HTMLInputElement>('[data-test="split-row"] input')
      setInput(inputs[0]!, '33')
      setInput(inputs[1]!, '0.5')
      await flushPromises()
      // 33.5 % typed; points derived from 7 would be 2 + 0 = 28.57 %.
      expect(one('[role="progressbar"]')?.getAttribute('aria-valuenow')).toBe('33.5')
      setInput(inputs[0]!, '99.5')
      await flushPromises()
      expect(one('[data-test="split-why"]')?.textContent?.trim()).toBe(
        'Every row needs a larger share.',
      )
    })

    it('says rows must add up to 100% instead of naming the amount', async () => {
      await openSplit('Game A / Game B', { amount: 7, settings: hidden })
      const inputs = all<HTMLInputElement>('[data-test="split-row"] input')
      setInput(inputs[0]!, '30')
      await flushPromises()
      expect(one('[data-test="split-why"]')?.textContent?.trim()).toBe('Rows must add up to 100%.')
    })
  })
})
