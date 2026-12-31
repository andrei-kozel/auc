import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json, lastOf } from '@/__tests__/fetchMock'
import { bidAction, cleanup, commands, mountBoard, page } from './boardHarness'
import { draggingBid } from '../dragState'
import { bid, sampleState } from '../__fixtures__/builders'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  useToast().clearAll()
})

function cards(wrapper: Awaited<ReturnType<typeof mountBoard>>['wrapper']) {
  return wrapper.findAll('[data-test="bid-card"]')
}

/** A DataTransfer stand-in (jsdom has none). */
function dataTransfer() {
  const data = new Map<string, string>()
  return {
    data,
    get types() {
      return [...data.keys()]
    },
    setData: (type: string, value: string) => void data.set(type, value),
    getData: (type: string) => data.get(type) ?? '',
    effectAllowed: 'none',
    dropEffect: 'none',
  }
}

describe('bid queue', () => {
  it('lists queued bids in the chosen order and saves a new order to settings', async () => {
    const { wrapper, api } = await mountBoard({
      routes: {
        'PUT /api/v1/settings': (request) =>
          new Response(JSON.stringify({ ...(request.body as object), version: 1 }), {
            status: 200,
          }),
      },
    })
    expect(cards(wrapper).map((c) => c.attributes('aria-label'))).toEqual([
      'Bid of 1,500 pts from night_owl_ru',
      'Bid of 600 pts from kira_m',
      'Bid of 300 pts from pixel_pete',
    ])
    const sort = wrapper.get('[data-test="queue-sort"]')
    expect(sort.attributes('aria-label')).toBe('Sort queue: Oldest first')
    await sort.trigger('click')
    await flushPromises()
    await page().get('[data-test="queue-sort-lowest"]').trigger('click')
    await flushPromises()
    expect(api.requests.find((r) => r.method === 'PUT')?.body).toMatchObject({
      display: { queueSort: 'lowest' },
    })
    expect(cards(wrapper)[0]?.attributes('aria-label')).toContain('pixel_pete')
  })

  it('adds a queue bid by hand', async () => {
    const { wrapper, api } = await mountBoard()
    await wrapper.get('[data-test="queue-add-toggle"]').trigger('click')
    await flushPromises()
    await wrapper.get('input[data-test="queue-add-nickname"]').setValue('viewer_one')
    await wrapper.get('input[data-test="queue-add-message"]').setValue('silksong pls')
    await wrapper.get('input[data-test="queue-add-amount"]').setValue('300')
    await wrapper.get('[data-test="queue-add-form"]').trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      {
        type: 'queue.add',
        payload: { nickname: 'viewer_one', message: 'silksong pls', amount: 300 },
      },
    ])
  })

  it('closes manual entry once the bid is in, and on Cancel or Escape', async () => {
    const { wrapper } = await mountBoard({ attach: true })
    const open = async () => {
      await wrapper.get('[data-test="queue-add-toggle"]').trigger('click')
      await flushPromises()
    }
    await open()
    await wrapper.get('input[data-test="queue-add-amount"]').setValue('300')
    await wrapper.get('[data-test="queue-add-form"]').trigger('submit')
    await flushPromises()
    expect(wrapper.find('[data-test="queue-add-form"]').exists()).toBe(false)
    expect(document.activeElement).toBe(wrapper.get('[data-test="queue-add-toggle"]').element)

    await open()
    await wrapper.get('[data-test="queue-add-cancel"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="queue-add-form"]').exists()).toBe(false)

    await open()
    await wrapper.get('input[data-test="queue-add-nickname"]').trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(wrapper.find('[data-test="queue-add-form"]').exists()).toBe(false)
  })

  it('keeps manual entry open when the bid fails', async () => {
    const { wrapper } = await mountBoard({
      routes: {
        'POST /api/v1/auctions/auc-1/commands': () =>
          json(409, { code: 'limit', message: 'x', limit: 'bids' }),
      },
    })
    await wrapper.get('[data-test="queue-add-toggle"]').trigger('click')
    await flushPromises()
    await wrapper.get('input[data-test="queue-add-amount"]').setValue('300')
    await wrapper.get('[data-test="queue-add-form"]').trigger('submit')
    await flushPromises()
    const amount = wrapper.get('input[data-test="queue-add-amount"]')
    expect((amount.element as HTMLInputElement).value).toBe('300')
  })

  it('offers "To {lot}" on an exact name match and places the bid', async () => {
    const { wrapper, api } = await mountBoard()
    const first = cards(wrapper)[0]!
    expect(first.get('[data-test="bid-to-lot"]').text()).toBe('To Elden Ring')
    expect(cards(wrapper)[2]!.find('[data-test="bid-to-lot"]').exists()).toBe(false)
    await first.get('[data-test="bid-to-lot"]').trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'queue.place', payload: { bidId: 'q-1', lotId: 'lot-1' } },
    ])
    expect(lastOf(useToast().toasts)?.message).toBe('Added 1,500 pts to Elden Ring')
  })

  it('a message over two lines matches the lot as one line, as the server does (review nit)', async () => {
    const state = sampleState()
    state.pending = [{ ...state.pending[0]!, message: 'Elden\nRing' }]
    const { wrapper } = await mountBoard({ state })
    expect(cards(wrapper)[0]!.get('[data-test="bid-to-lot"]').text()).toBe('To Elden Ring')
  })

  it('places a bid with the keyboard menu, creates a lot from it, picks a random lot and deletes', async () => {
    vi.spyOn(Math, 'random').mockReturnValue(0.99)
    const { wrapper, api } = await mountBoard()
    const card = cards(wrapper)[2]!
    await bidAction(card, 'bid-place')
    const options = page().findAll('[data-test="bid-place-option"]')
    expect(options).toHaveLength(4)
    await options[2]!.trigger('click')
    await flushPromises()
    await bidAction(card, 'bid-new-lot')
    expect(
      (page().get('[data-test="bid-new-lot-form"] input').element as HTMLInputElement).value,
    ).toBe('some indie horror idk, signalis?')
    await page().get('[data-test="bid-new-lot-form"] input').setValue('Signalis')
    await page().get('[data-test="bid-new-lot-form"]').trigger('submit')
    await flushPromises()
    await bidAction(card, 'bid-random')
    await flushPromises()
    await bidAction(card, 'bid-delete')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'queue.place', payload: { bidId: 'q-3', lotId: 'lot-3' } },
      { type: 'queue.createLot', payload: { bidId: 'q-3', name: 'Signalis' } },
      { type: 'queue.place', payload: { bidId: 'q-3', lotId: 'lot-4' } },
      { type: 'queue.delete', payload: { bidId: 'q-3' } },
    ])
  })

  it('drags a bid onto a lot', async () => {
    const { wrapper, api } = await mountBoard()
    const transfer = dataTransfer()
    await cards(wrapper)[1]!.trigger('dragstart', { dataTransfer: transfer })
    expect(draggingBid.value?.id).toBe('q-2')
    const row = wrapper.findAll('[data-test="lot-row"]')[2]!
    await row.trigger('dragover', { dataTransfer: transfer })
    expect(row.text()).toContain('Drop to add 600 pts here')
    await row.trigger('drop', { dataTransfer: transfer })
    await cards(wrapper)[1]!.trigger('dragend')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'queue.place', payload: { bidId: 'q-2', lotId: 'lot-3' } },
    ])
    expect(draggingBid.value).toBeNull()
  })

  it('ignores drags that are not queued bids', async () => {
    const { wrapper, api } = await mountBoard()
    const transfer = dataTransfer()
    transfer.setData('text/plain', 'hello')
    const row = wrapper.findAll('[data-test="lot-row"]')[0]!
    await row.trigger('drop', { dataTransfer: transfer })
    await flushPromises()
    expect(commands(api.requests)).toEqual([])
  })

  it('shows a limit error from the server', async () => {
    const { wrapper } = await mountBoard({
      routes: {
        'POST /api/v1/auctions/auc-1/commands': () =>
          new Response(JSON.stringify({ code: 'limit', message: 'x', limit: 'bids' }), {
            status: 409,
          }),
      },
    })
    await bidAction(cards(wrapper)[0]!, 'bid-delete')
    await flushPromises()
    expect(lastOf(useToast().toasts)).toMatchObject({
      tone: 'danger',
      message: 'This auction has reached its limit of 10,000 bids.',
    })
  })

  it('keeps amounts out of the placed toast when amounts are hidden', async () => {
    const { wrapper } = await mountBoard({
      settings: {
        display: {
          showChances: true,
          hideAmounts: true,
          pinning: true,
          queueSort: 'oldest',
          lotSort: 'amount',
        },
      },
    })
    await cards(wrapper)[0]!.get('[data-test="bid-to-lot"]').trigger('click')
    await flushPromises()
    expect(lastOf(useToast().toasts)?.message).toBe('Added to Elden Ring')
  })

  it('moves focus to the next card when the focused card disappears', async () => {
    const { wrapper, fake } = await mountBoard()
    document.body.append(wrapper.element)
    const remove = cards(wrapper)[1]!.get('[data-test="bid-more"]').element as HTMLButtonElement
    remove.focus()
    expect(document.activeElement).toBe(remove)
    fake.events('auc-1', [
      {
        seq: 13,
        type: 'BidRemoved',
        at: '',
        actor: { kind: 'streamer' },
        ops: [{ op: 'bid.remove', bidId: 'q-2' }],
      },
    ])
    await flushPromises()
    const next = cards(wrapper)[1]!
    expect(next.attributes('aria-label')).toContain('pixel_pete')
    expect(next.element.contains(document.activeElement)).toBe(true)
  })

  it('a 401 on a command says the session ended and offers to log in', async () => {
    const { wrapper } = await mountBoard({
      routes: {
        'POST /api/v1/auctions/auc-1/commands': () =>
          new Response(JSON.stringify({ code: 'unauthorized', message: 'x' }), { status: 401 }),
      },
    })
    await bidAction(cards(wrapper)[0]!, 'bid-delete')
    await flushPromises()
    expect(lastOf(useToast().toasts)).toMatchObject({
      message: 'Your session ended. Log in again to keep going.',
      actionLabel: 'Log in',
    })
  })
})

describe('new lot from a bid (nit)', () => {
  it('cuts a long message by characters, never through an emoji', async () => {
    const message = `${'a'.repeat(199)}😀 and more`
    const s = sampleState()
    s.pending = [bid('q-9', 10, { message, fromQueue: true, nickname: 'emoji_fan' })]
    const { wrapper } = await mountBoard({ state: s })
    await bidAction(cards(wrapper)[0]!, 'bid-new-lot')
    const value = (page().get('[data-test="bid-new-lot-form"] input').element as HTMLInputElement)
      .value
    expect(value).toBe(`${'a'.repeat(199)}😀`)
    expect([...value]).toHaveLength(200)
  })
})

describe('focus after the last queued bid goes (QA NEW-A1)', () => {
  it('moves to "Add bid", not the page, when the only card is placed from its menu', async () => {
    const s = sampleState()
    s.pending = [bid('q-1', 10, { message: 'x', fromQueue: true, nickname: 'solo' })]
    const { wrapper, fake } = await mountBoard({ state: s })
    document.body.append(wrapper.element)
    const trigger = cards(wrapper)[0]!.get('[data-test="bid-place"]').element as HTMLButtonElement
    trigger.focus()
    trigger.click()
    await flushPromises()
    await new Promise((resolve) => requestAnimationFrame(resolve))
    expect(
      document.querySelector('[role="dialog"][data-owner]')?.contains(document.activeElement),
    ).toBe(true)
    fake.events('auc-1', [
      {
        seq: 13,
        type: 'BidRemoved',
        at: '',
        actor: { kind: 'streamer' },
        ops: [{ op: 'bid.remove', bidId: 'q-1' }],
      },
    ])
    await flushPromises()
    expect(document.activeElement).toBe(wrapper.get('[data-test="queue-add-toggle"]').element)
  })

  it('also when the only card is deleted from its own menu', async () => {
    const s = sampleState()
    s.pending = [bid('q-1', 10, { message: 'x', fromQueue: true, nickname: 'solo' })]
    const { wrapper, fake } = await mountBoard({ state: s })
    document.body.append(wrapper.element)
    ;(cards(wrapper)[0]!.get('[data-test="bid-more"]').element as HTMLButtonElement).focus()
    fake.events('auc-1', [
      {
        seq: 13,
        type: 'BidRemoved',
        at: '',
        actor: { kind: 'streamer' },
        ops: [{ op: 'bid.remove', bidId: 'q-1' }],
      },
    ])
    await flushPromises()
    expect(document.activeElement).toBe(wrapper.get('[data-test="queue-add-toggle"]').element)
  })
})
