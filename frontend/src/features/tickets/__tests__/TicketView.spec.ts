import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { json, mockApi } from '@/__tests__/fetchMock'
import { mountPublic } from '@/features/public/__tests__/publicHarness'
import type { WheelTicket } from '@/shared/api/generated/dto'
import { drawnTicket } from '../__fixtures__/tickets'
import TicketView from '../TicketView.vue'

async function open(ticket: WheelTicket | null, locale: 'en' | 'ru' = 'en') {
  const api = mockApi({
    'GET /api/public/tickets/t-2': () =>
      ticket ? json(200, ticket) : json(404, { code: 'not_found', message: '' }),
  })
  const { wrapper } = await mountPublic(TicketView, '/tickets/t-2', { id: 't-2' }, { locale })
  await flushPromises()
  const text = (name: string) => wrapper.get(`[data-test="ticket-${name}"]`).text()
  const has = (name: string) => wrapper.find(`[data-test="ticket-${name}"]`).exists()
  return { wrapper, api, text, has }
}
/** The check runs in WebCrypto: waits for its verdict. */
const verdictOf = (text: (name: string) => string) =>
  vi.waitFor(() => {
    const shown = text('verdict')
    if (shown.includes('Checking') || shown.includes('Проверяем')) throw new Error('not yet')
    return shown
  })

afterEach(() => {
  vi.unstubAllGlobals()
  document.head.querySelectorAll('meta[name="robots"]').forEach((el) => el.remove())
})

describe('TicketView (M7-03)', () => {
  it.each(['normal', 'dropout', 'dropoutClassic', 'battle'] as const)(
    '%s: repeats the draws and says that the result matches',
    async (format) => {
      const { text, wrapper } = await open(await drawnTicket(format))
      expect(await verdictOf(text)).toContain('The result matches')
      expect(wrapper.find('.verdict--good').exists()).toBe(true)
    },
  )

  it('shows the lots with exact points, their chances and the order of leaving', async () => {
    const ticket = await drawnTicket('dropout')
    const { wrapper, text } = await open(ticket)
    expect(text('lots')).toContain('9,007,199,254,740,993 pts')
    expect(text('lots')).toContain('Lot 4')
    expect(wrapper.findAll('[data-test="ticket-out"] li')).toHaveLength(3)
    expect(wrapper.findAll('[data-test="ticket-all"] li')).toHaveLength(3)
    expect(wrapper.get('[aria-current="page"]').text()).toBe('Ticket 2')
    expect(text('meaning')).toContain('does not protect against the operator')
    expect(document.querySelector('meta[name="robots"]')?.getAttribute('content')).toBe('noindex')
  })

  it('says so when the winner was changed', async () => {
    const ticket = await drawnTicket('normal')
    ticket.draw!.winner = ticket.draw!.slots.find((s) => s.key !== ticket.draw!.winner)!.key
    const { text } = await open(ticket)
    expect(await verdictOf(text)).toContain('The result does not match')
    expect(text('verdict')).toContain('got another result')
  })

  it('says so when the number is not the promised one', async () => {
    const { text } = await open(await drawnTicket('dropout', { hash: '0'.repeat(64) }))
    expect(await verdictOf(text)).toContain('does not belong to the fingerprint')
  })

  it('a given-up game has only its number checked', async () => {
    const ticket = await drawnTicket('dropout', { state: 'cancelled' })
    delete ticket.draw!.winner
    ticket.draw!.out = []
    const { text, has } = await open(ticket)
    expect(await verdictOf(text)).toContain('The number matches its fingerprint')
    expect(text('about')).toContain('given up')
    expect(has('winner')).toBe(false)
  })

  it.each(['winner', 'draw'] as const)(
    'a finished ticket without its %s earns no green check',
    async (missing) => {
      const ticket = await drawnTicket()
      if (missing === 'draw') delete ticket.draw
      else delete ticket.draw!.winner
      const { text, wrapper } = await open(ticket)
      expect(await verdictOf(text)).toContain('The result could not be checked')
      expect(wrapper.find('.verdict--good').exists()).toBe(false)
    },
  )

  it('has no verdict while the number is secret, and can be refreshed', async () => {
    const { seed: _seed, draw: _draw, ...rest } = await drawnTicket('dropout', { state: 'playing' })
    void _seed
    void _draw
    const { wrapper, text, has, api } = await open(rest)
    expect(has('verdict')).toBe(false)
    expect(text('seed')).toBe('Still secret')
    await wrapper.get('[data-test="ticket-refresh"]').trigger('click')
    await flushPromises()
    expect(api.requests.filter((r) => r.url.includes('/tickets/'))).toHaveLength(2)
  })

  it('does not blame the ticket when the browser cannot check', async () => {
    const ticket = await drawnTicket()
    vi.stubGlobal('crypto', {})
    const { text } = await open(ticket)
    expect(await verdictOf(text)).toContain('can’t run the check')
  })

  it('knows no such ticket; speaks Russian', async () => {
    expect((await open(null)).text('not-found')).toContain('There is no such ticket')
    const { text } = await open(await drawnTicket('battle'), 'ru')
    expect(await verdictOf(text)).toContain('Результат совпадает')
  })
})
