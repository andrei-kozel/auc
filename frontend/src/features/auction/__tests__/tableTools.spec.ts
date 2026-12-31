import { afterEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { deferred, json, lastOf, type RecordedRequest } from '@/__tests__/fetchMock'
import type { SaveSummary } from '@/shared/api/contract'
import { cleanup, commands, menuAction, menuItems, mountBoard, page } from './boardHarness'
import { useAuctionStore } from '../store'
import { bid, lot, meta, state } from '../__fixtures__/builders'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  useToast().clearAll()
})

function one<T extends Element = HTMLElement>(selector: string): T | null {
  return document.querySelector<T>(selector)
}

function all<T extends Element = HTMLElement>(selector: string): T[] {
  return [...document.querySelectorAll<T>(selector)]
}

function type(el: HTMLInputElement | HTMLTextAreaElement | null, value: string) {
  if (!el) throw new Error('no element')
  el.value = value
  el.dispatchEvent(new Event('input'))
}

const summary = (id: string, name: string, kind = 'named'): SaveSummary => ({
  id,
  kind,
  name,
  auctionType: 'games',
  typeLabel: '',
  lotCount: 2,
  total: 300,
  createdAt: '2026-11-21T18:00:00Z',
  updatedAt: '2026-11-21T18:00:00Z',
})

const writes = (requests: RecordedRequest[]) =>
  requests
    .filter((r) => r.url.startsWith('/api/v1/saves') && r.method !== 'GET')
    .map((r) => ({ method: r.method, url: r.url, body: r.body }))

describe('clear all', () => {
  it('asks first, clears, and undoes the clear from the toast', async () => {
    let seq = 12
    const { wrapper, api } = await mountBoard({
      routes: {
        'POST /api/v1/auctions/auc-1/commands': () => {
          seq += 1
          return json(200, { seq, firstSeq: seq })
        },
      },
    })
    await wrapper.get('[data-test="tools-clear"]').trigger('click')
    await flushPromises()
    one('[data-test="clear-confirm"]')?.click()
    await flushPromises()
    const toast = lastOf(useToast().toasts)
    expect(toast).toMatchObject({ message: 'All lots cleared.', actionLabel: 'Undo' })
    toast?.onAction?.()
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'lots.clear', payload: {} },
      { type: 'undo', payload: { seqs: [13] } },
    ])
    expect(lastOf(useToast().toasts)?.message).toBe('The lots are back.')
  })
})

describe('clear all undo stays with its auction (M1 review H11)', () => {
  async function clearAuc1(routes: NonNullable<Parameters<typeof mountBoard>[0]>['routes'] = {}) {
    const mounted = await mountBoard({ routes })
    await mounted.wrapper.get('[data-test="tools-clear"]').trigger('click')
    await flushPromises()
    one('[data-test="clear-confirm"]')?.click()
    await flushPromises()
    return mounted
  }

  it('an Undo clicked after another auction became live sends nothing', async () => {
    const { api, fake } = await clearAuc1()
    const offer = lastOf(useToast().toasts)
    expect(offer?.actionLabel).toBe('Undo')
    const store = useAuctionStore()
    store.follow({
      id: 'auc-2',
      name: 'Saturday',
      type: 'games',
      typeLabel: '',
      status: 'live',
      createdAt: '2026-11-21T21:00:00Z',
    })
    fake.snapshot('auc-2', state({ seq: 1, auction: meta({ id: 'auc-2', name: 'Saturday' }) }))
    await flushPromises()
    offer?.onAction?.()
    await flushPromises()
    expect(api.requests.filter((r) => r.url.endsWith('/commands')).map((r) => r.url)).toEqual([
      '/api/v1/auctions/auc-1/commands',
    ])
    expect(lastOf(useToast().toasts)?.message).toBe(
      'That auction is no longer open, so the clear can’t be undone here.',
    )
  })

  it('stops the 429 countdown when the board goes away', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'setTimeout', 'clearTimeout'] })
    let calls = 0
    const { wrapper, api } = await clearAuc1({
      'POST /api/v1/auctions/auc-1/commands': () => {
        calls += 1
        if (calls === 2)
          return json(429, { code: 'rate_limited', message: 'x' }, { 'Retry-After': '2' })
        return json(200, { seq: 20 + calls, firstSeq: 20 + calls })
      },
    })
    lastOf(useToast().toasts)?.onAction?.() // Undo → 429 → countdown
    await flushPromises()
    const waiting = lastOf(useToast().toasts)
    expect(waiting?.message).toBe('Too many changes at once. Undo in 2 s.')
    waiting?.onAction?.() // asked to undo once the wait is over
    wrapper.unmount()
    await vi.advanceTimersByTimeAsync(5000)
    expect(commands(api.requests).map((c) => c.type)).toEqual(['lots.clear', 'undo'])
    expect(useToast().toasts.some((t) => t.id === waiting?.id)).toBe(false)
    vi.useRealTimers()
  })

  it('keeps the confirmation open when clearing fails', async () => {
    await clearAuc1({
      'POST /api/v1/auctions/auc-1/commands': () => json(409, { code: 'ended', message: 'x' }),
    })
    expect(one('[data-test="clear-confirm"]')).not.toBeNull()
  })
})

describe('undo after clear all is kept through a 429 (BUG-02)', () => {
  it('counts down Retry-After, then offers Undo again and undoes', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'setTimeout', 'clearTimeout'] })
    let calls = 0
    const { wrapper, api } = await mountBoard({
      routes: {
        'POST /api/v1/auctions/auc-1/commands': () => {
          calls += 1
          if (calls === 2)
            return json(429, { code: 'rate_limited', message: 'x' }, { 'Retry-After': '2' })
          return json(200, { seq: 20 + calls, firstSeq: 20 + calls })
        },
      },
    })
    await wrapper.get('[data-test="tools-clear"]').trigger('click')
    await flushPromises()
    one('[data-test="clear-confirm"]')?.click()
    await flushPromises()
    lastOf(useToast().toasts)?.onAction?.() // Undo → 429
    await flushPromises()
    const waiting = lastOf(useToast().toasts)
    expect(waiting).toMatchObject({
      message: 'Too many changes at once. Undo in 2 s.',
      actionLabel: 'Undo',
    })
    await vi.advanceTimersByTimeAsync(1000)
    expect(lastOf(useToast().toasts)?.message).toBe('Too many changes at once. Undo in 1 s.')
    await vi.advanceTimersByTimeAsync(1000)
    const ready = lastOf(useToast().toasts)
    expect(ready).toMatchObject({ message: 'You can undo the clear now.', actionLabel: 'Undo' })
    ready?.onAction?.()
    await flushPromises()
    expect(commands(api.requests).map((c) => c.type)).toEqual(['lots.clear', 'undo', 'undo'])
    expect(lastOf(useToast().toasts)?.message).toBe('The lots are back.')
    vi.useRealTimers()
  })
})

describe('rate limits', () => {
  it('shows the wait from a 429 on clear all, without retrying', async () => {
    const { wrapper, api } = await mountBoard({
      routes: {
        'POST /api/v1/auctions/auc-1/commands': () =>
          json(429, { code: 'rate_limited', message: 'x' }, { 'Retry-After': '3' }),
      },
    })
    await wrapper.get('[data-test="tools-clear"]').trigger('click')
    await flushPromises()
    one('[data-test="clear-confirm"]')?.click()
    await flushPromises()
    expect(commands(api.requests)).toHaveLength(1)
    expect(lastOf(useToast().toasts)?.message).toBe('Too many requests. Try again in 3 s.')
  })
})

describe('saves', () => {
  async function openSaves(routes: NonNullable<Parameters<typeof mountBoard>[0]>['routes'] = {}) {
    const mounted = await mountBoard({
      routes: {
        'GET /api/v1/saves': () =>
          json(200, {
            items: [
              summary('s1', 'Friday'),
              summary('auto', 'Autosave', 'autosave'),
              summary('safe', 'Thursday', 'safety'),
            ],
          }),
        'GET /api/v1/saves/s1': () =>
          json(200, {
            ...summary('s1', 'Friday'),
            lots: [
              { name: 'A', amount: 100 },
              { name: 'B', amount: 200 },
            ],
          }),
        ...routes,
      },
    })
    await mounted.wrapper.get('[data-test="tools-saves"]').trigger('click')
    await flushPromises()
    return mounted
  }

  it('lists named saves, the autosave and the safety copy (read-only slots)', async () => {
    await openSaves()
    const items = all('[data-test="save-item"]')
    expect(items.map((i) => i.querySelector('strong')?.textContent)).toEqual([
      'Friday',
      'Autosave',
      'Thursday',
    ])
    const behind = (item: HTMLElement) => menuItems(new DOMWrapper<Element>(item), 'save-more')
    expect(await behind(items[0]!)).toEqual(['save-export', 'save-overwrite', 'save-delete'])
    expect(await behind(items[1]!)).toEqual(['save-export'])
    expect(await behind(items[2]!)).toEqual(['save-export'])
  })

  it('saves the current table; a taken name offers overwrite', async () => {
    let posts = 0
    const { api } = await openSaves({
      'POST /api/v1/saves': () => {
        posts += 1
        return json(409, { code: 'save_name_taken', message: 'x' })
      },
      'PUT /api/v1/saves/s1': () => json(200, { ...summary('s1', 'Friday'), lots: [] }),
    })
    type(one<HTMLInputElement>('[data-test="save-create"] input'), 'friday')
    one('[data-test="save-create"]')?.dispatchEvent(new Event('submit', { cancelable: true }))
    await flushPromises()
    expect(posts).toBe(1)
    expect(document.body.textContent).toContain('A save with this name exists.')
    one('[data-test="save-overwrite-taken"]')?.click()
    await flushPromises()
    expect(writes(api.requests)).toEqual([
      { method: 'POST', url: '/api/v1/saves', body: { name: 'friday', fromAuctionId: 'auc-1' } },
      { method: 'PUT', url: '/api/v1/saves/s1', body: { name: 'Friday', fromAuctionId: 'auc-1' } },
    ])
  })

  it('loads a save as one lots.replace (replace or append)', async () => {
    const { api } = await openSaves()
    one('[data-test="save-load"]')?.click()
    await flushPromises()
    one('[data-test="save-load-replace"]')?.click()
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      {
        type: 'lots.replace',
        payload: {
          mode: 'replace',
          reason: 'load',
          sourceName: 'Friday',
          lots: [
            { name: 'A', amount: 100 },
            { name: 'B', amount: 200 },
          ],
        },
      },
    ])
  })

  it.each([
    [4000, 'its locked shares would reach 100%'],
    [3999, 'value is out of range'],
  ])('a refused save with %i bp of locks on top of 60%% says why', async (bp, message) => {
    const mounted = await mountBoard({
      state: state({
        seq: 4,
        lots: [lot('a', 1, 'A', [bid('b1', 100)], { lockedBp: 6000 })],
      }),
      routes: {
        'GET /api/v1/saves': () => json(200, { items: [summary('s1', 'Friday')] }),
        'GET /api/v1/saves/s1': () =>
          json(200, {
            ...summary('s1', 'Friday'),
            lots: [{ name: 'B', amount: 200, lockedBp: bp }],
          }),
        'POST /api/v1/auctions/auc-1/commands': () =>
          json(400, { code: 'invalid', message: 'locked lots would hold 100%' }),
      },
    })
    await mounted.wrapper.get('[data-test="tools-saves"]').trigger('click')
    await flushPromises()
    one('[data-test="save-load"]')?.click()
    await flushPromises()
    one('[data-test="save-load-append"]')?.click()
    await flushPromises()
    const { toasts } = useToast()
    expect(toasts[toasts.length - 1]?.message).toContain(message)
  })

  it('cannot be closed while a load is in flight (H12)', async () => {
    const answer = deferred<Response>()
    await openSaves({ 'POST /api/v1/auctions/auc-1/commands': () => answer.promise })
    one('[data-test="save-load"]')?.click()
    await flushPromises()
    one('[data-test="save-load-replace"]')?.click()
    await flushPromises()
    const close = one<HTMLButtonElement>('[data-test="modal-close"]')!
    expect(close.getAttribute('aria-disabled')).toBe('true')
    close.click()
    await flushPromises()
    expect(one('[data-test="save-load-replace"]')).not.toBeNull()
    answer.resolve(json(200, { seq: 13, firstSeq: 13 }))
    await flushPromises()
    expect(one('[data-test="save-item"]')).toBeNull() // closed after the load
  })

  it('explains a save over the bid or lot limit and a body that is too large (backend change)', async () => {
    let answer = json(409, { code: 'limit', message: 'x', limit: 'bids' })
    await openSaves({ 'POST /api/v1/saves': () => answer })
    const submitSave = async () => {
      type(one<HTMLInputElement>('[data-test="save-create"] input'), 'Big')
      one('[data-test="save-create"]')?.dispatchEvent(new Event('submit', { cancelable: true }))
      await flushPromises()
    }
    await submitSave()
    expect(lastOf(useToast().toasts)?.message).toBe(
      'This table needs more than 10,000 bids, more than an auction can hold. Save fewer or smaller lots.',
    )
    answer = json(413, { code: 'bad_request', message: 'request body too large' })
    await submitSave()
    expect(lastOf(useToast().toasts)?.message).toBe(
      'That is too large to send. Try fewer lots or a smaller file.',
    )
  })

  it('deletes after a confirmation', async () => {
    const { api } = await openSaves({
      'DELETE /api/v1/saves/s1': () => new Response(null, { status: 204 }),
    })
    await menuAction(page(), 'save-more', 'save-delete')
    expect(writes(api.requests)).toEqual([])
    one('[data-test="save-confirm-delete"]')?.click()
    await flushPromises()
    expect(writes(api.requests).map((w) => `${w.method} ${w.url}`)).toEqual([
      'DELETE /api/v1/saves/s1',
    ])
  })
})

describe('import and export', () => {
  async function openImport(routes: NonNullable<Parameters<typeof mountBoard>[0]>['routes'] = {}) {
    const mounted = await mountBoard({ routes })
    await mounted.wrapper.get('[data-test="tools-import"]').trigger('click')
    await flushPromises()
    return mounted
  }

  function tab(label: string) {
    all('[role="tab"]')
      .find((t) => t.textContent?.trim() === label)
      ?.click()
  }

  it('imports a pasted list into the table', async () => {
    const { api } = await openImport()
    tab('Pasted list')
    await flushPromises()
    type(
      one<HTMLTextAreaElement>('textarea[data-test="import-list"]'),
      'Elden Ring, 1 500\nHades II',
    )
    await flushPromises()
    expect(one('[data-test="import-preview"]')?.textContent).toContain('2 lots · 1,500 pts')
    one('[data-test="import-submit"]')?.click()
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      {
        type: 'lots.replace',
        payload: {
          mode: 'append',
          reason: 'import',
          lots: [
            { name: 'Elden Ring', amount: 1500 },
            { name: 'Hades II', amount: 0 },
          ],
        },
      },
    ])
  })

  it('keeps Cancel and the close button inactive while importing (H12)', async () => {
    const answer = deferred<Response>()
    await openImport({ 'POST /api/v1/auctions/auc-1/commands': () => answer.promise })
    tab('Pasted list')
    await flushPromises()
    type(one<HTMLTextAreaElement>('textarea[data-test="import-list"]'), 'Elden Ring, 100')
    await flushPromises()
    one('[data-test="import-submit"]')?.click()
    await flushPromises()
    expect(one<HTMLButtonElement>('[data-test="import-cancel"]')?.disabled).toBe(true)
    one('[data-test="modal-close"]')?.click()
    await flushPromises()
    expect(one('[data-test="import-preview"]')).not.toBeNull()
    answer.resolve(json(200, { seq: 13, firstSeq: 13 }))
    await flushPromises()
    expect(one('[data-test="import-preview"]')).toBeNull()
  })

  it('shows dropped links as warnings, not errors (nit)', async () => {
    await openImport()
    const text = JSON.stringify({
      format: 'auc.lots',
      version: 1,
      name: 'Friday',
      auctionType: 'games',
      lots: [{ name: 'A', amount: 1, links: [{ kind: 'x', url: 'javascript:alert(1)' }] }],
    })
    const input = one<HTMLInputElement>('[data-test="import-file"]')!
    Object.defineProperty(input, 'files', { value: [new File([text], 'friday.json')] })
    input.dispatchEvent(new Event('change'))
    await vi.waitFor(() => expect(one('[data-test="import-issues"] li')).not.toBeNull())
    expect(one('[data-test="import-issues"] li')?.classList).toContain('import__issue--warning')
  })

  it('counts the table’s bids and locks when appending (review)', async () => {
    const table = state({
      seq: 4,
      lots: [lot('a', 1, 'A', [bid('b1', 100), bid('b2', 100)], { lockedBp: 6000 })],
      limits: { maxBids: 4, maxLots: 2000 },
    })
    const mounted = await mountBoard({ state: table })
    await mounted.wrapper.get('[data-test="tools-import"]').trigger('click')
    await flushPromises()
    tab('Pasted list')
    await flushPromises()
    type(one<HTMLTextAreaElement>('textarea[data-test="import-list"]'), 'Big, 3 000 000 000')
    await flushPromises()
    // 3 bids for the new lot + 2 already in the table > 4.
    expect(one('[data-test="import-too-many-bids"]')?.textContent).toContain('would make 5')
    expect(one<HTMLButtonElement>('[data-test="import-submit"]')?.disabled).toBe(true)
    all('[role="radio"]')
      .find((r) => r.textContent?.trim() === 'Replace')
      ?.click()
    await flushPromises()
    expect(one('[data-test="import-too-many-bids"]')).toBeNull()
    expect(one<HTMLButtonElement>('[data-test="import-submit"]')?.disabled).toBe(false)
  })

  it('imports CSV with picked columns into a new save', async () => {
    const { api } = await openImport({
      'POST /api/v1/saves': () => json(201, { ...summary('s9', 'From CSV'), lots: [] }),
    })
    tab('CSV')
    await flushPromises()
    type(
      one<HTMLTextAreaElement>('textarea[data-test="import-csv"]'),
      'id;title;points\n1;Elden Ring;9 000\n2;Frieren;300\n',
    )
    await flushPromises()
    expect(one<HTMLSelectElement>('select[data-test="import-name-column"]')?.value).toBe('1')
    expect(one<HTMLSelectElement>('select[data-test="import-cost-column"]')?.value).toBe('2')
    expect(
      one<HTMLInputElement>('[data-test="import-header"] input, input[data-test="import-header"]')
        ?.checked,
    ).toBe(true)
    all('[role="radio"]')
      .find((r) => r.textContent?.trim() === 'To saves')
      ?.click()
    await flushPromises()
    type(one<HTMLInputElement>('input[data-test="import-save-name"]'), 'From CSV')
    await flushPromises()
    one('[data-test="import-submit"]')?.click()
    await flushPromises()
    expect(writes(api.requests)).toEqual([
      {
        method: 'POST',
        url: '/api/v1/saves',
        body: {
          name: 'From CSV',
          lots: [
            { name: 'Elden Ring', amount: 9000 },
            { name: 'Frieren', amount: 300 },
          ],
        },
      },
    ])
  })

  it('exports the table as an auc.lots file that imports back identically', async () => {
    const blobs: Blob[] = []
    vi.stubGlobal('URL', {
      ...URL,
      createObjectURL: (blob: Blob) => {
        blobs.push(blob)
        return 'blob:x'
      },
      revokeObjectURL: () => {},
    })
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    const { wrapper } = await mountBoard()
    await wrapper.get('[data-test="tools-export"]').trigger('click')
    const text = await blobs[0]!.text()
    const file = JSON.parse(text)
    expect(file).toMatchObject({
      format: 'auc.lots',
      version: 1,
      name: 'Friday games night',
      auctionType: 'games',
    })
    expect(file.lots).toHaveLength(4)
    const { parseLotsFile } = await import('../lotsFile')
    expect(parseLotsFile(text).lots).toEqual(file.lots)
  })

  it('keeps the user’s CSV column choice when the text is edited', async () => {
    await openImport()
    tab('CSV')
    await flushPromises()
    const area = one<HTMLTextAreaElement>('textarea[data-test="import-csv"]')
    type(area, 'id;title;points\n1;Elden Ring;9 000\n')
    await flushPromises()
    const name = one<HTMLSelectElement>('select[data-test="import-name-column"]')!
    name.value = '0'
    name.dispatchEvent(new Event('change'))
    await flushPromises()
    type(area, 'id;title;points\n1;Elden Ring;9 000\n2;Frieren;300\n')
    await flushPromises()
    expect(one<HTMLSelectElement>('select[data-test="import-name-column"]')?.value).toBe('0')
  })

  it('refuses text over 2 MB and truncates a long save name to 100 characters', async () => {
    const { api } = await openImport({
      'POST /api/v1/saves': () => json(201, { ...summary('s9', 'x'), lots: [] }),
    })
    tab('Pasted list')
    await flushPromises()
    type(one<HTMLTextAreaElement>('textarea[data-test="import-list"]'), 'A\n'.repeat(1_100_000))
    await flushPromises()
    expect(one('[data-test="import-too-big"]')).not.toBeNull()
    expect(one<HTMLButtonElement>('[data-test="import-submit"]')?.disabled).toBe(true)
    type(one<HTMLTextAreaElement>('textarea[data-test="import-list"]'), 'A, 5')
    all('[role="radio"]')
      .find((r) => r.textContent?.trim() === 'To saves')
      ?.click()
    await flushPromises()
    const nameInput = one<HTMLInputElement>('input[data-test="import-save-name"]')!
    nameInput.removeAttribute('maxlength')
    type(nameInput, 'n'.repeat(150))
    await flushPromises()
    one('[data-test="import-submit"]')?.click()
    await flushPromises()
    const body = writes(api.requests)[0]?.body as { name: string }
    expect(body.name).toHaveLength(100)
  })
})
