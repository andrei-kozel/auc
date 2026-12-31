import { DOMWrapper, flushPromises, type VueWrapper } from '@vue/test-utils'
import { setRealtimeClient } from '@/shared/api/ws'
import { json, mockApi, type Handler, type RecordedRequest } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import type { Me } from '@/shared/api/generated/dto'
import type { AuctionState, AuctionSummary, Settings } from '@/shared/api/contract'
import { defaultSettings } from '@/features/settings/store'
import AuctionBoardView from '../views/AuctionBoardView.vue'
import { createFakeRealtime } from '../__fixtures__/fakeRealtime'
import { sampleState } from '../__fixtures__/builders'

export const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

export function summaryOf(state: AuctionState): AuctionSummary {
  const { auction } = state
  return {
    id: auction.id,
    name: auction.name,
    type: auction.type,
    typeLabel: auction.typeLabel,
    status: auction.status,
    createdAt: auction.createdAt,
  }
}

/** The commands POSTed so far: [{type, payload}]. */
export function commands(requests: RecordedRequest[]) {
  return requests
    .filter((r) => r.method === 'POST' && r.url.endsWith('/commands'))
    .map((r) => {
      const body = r.body as { type: string; payload: unknown }
      return { type: body.type, payload: body.payload }
    })
}

const mountedBoards: { unmount: () => void }[] = []

/** Mounts the board on a live auction (sample state unless given). */
export async function mountBoard(
  options: {
    state?: AuctionState
    settings?: Partial<Settings>
    routes?: Record<string, Handler>
    locale?: 'en' | 'ru'
    /** Attach to the document (focus tests). */
    attach?: boolean
  } = {},
) {
  const state = options.state ?? sampleState()
  const fake = createFakeRealtime(() => Date.parse('2026-11-21T19:00:00Z'))
  setRealtimeClient(fake)
  let seq = state.seq
  const api = mockApi({
    'GET /api/v1/auctions/current': () => json(200, { auction: summaryOf(state) }),
    'GET /api/v1/settings': () => json(200, { ...defaultSettings(), ...options.settings }),
    [`POST /api/v1/auctions/${state.auction.id}/commands`]: () => {
      seq += 1
      return json(200, { seq, firstSeq: seq })
    },
    ...options.routes,
  })
  const mounted = await mountView(AuctionBoardView, '/', {
    me,
    locale: options.locale,
    attach: options.attach,
  })
  mountedBoards.push(mounted.wrapper)
  await flushPromises()
  fake.snapshot(state.auction.id, state)
  await flushPromises()
  return { ...mounted, fake, api, state }
}

export function cleanup() {
  for (const wrapper of mountedBoards.splice(0)) wrapper.unmount()
  setRealtimeClient(undefined)
  document.body.innerHTML = ''
}

/** The whole document: popover panels are teleported to <body>, outside the mounted board. */
export function page() {
  return new DOMWrapper(document.body)
}

/** What a bid card offers, as `data-test` names: its buttons, then what is behind its "⋯". */
export async function bidActions(
  card: Pick<DOMWrapper<Element> | VueWrapper, 'find' | 'findAll' | 'get'>,
): Promise<string[]> {
  const shown = card.findAll('.bid-card__actions button').map((b) => b.attributes('data-test'))
  if (!shown.includes('bid-more')) return shown as string[]
  await card.get('[data-test="bid-more"]').trigger('click')
  await flushPromises()
  const behind = page()
    .findAll('.a-menu__item')
    .map((b) => b.attributes('data-test'))
  await card.get('[data-test="bid-more"]').trigger('click')
  await flushPromises()
  return [...shown.filter((name) => name !== 'bid-more'), ...behind] as string[]
}

/** Uses an action of a bid card: its button, else the one behind "⋯". */
export async function bidAction(
  card: Pick<DOMWrapper<Element> | VueWrapper, 'find' | 'findAll' | 'get'>,
  name: string,
): Promise<void> {
  const button = card.find(`[data-test="${name}"]`)
  if (button.exists()) await button.trigger('click')
  else {
    await card.get('[data-test="bid-more"]').trigger('click')
    await flushPromises()
    await page().get(`.a-menu__item[data-test="${name}"]`).trigger('click')
  }
  await flushPromises()
}
