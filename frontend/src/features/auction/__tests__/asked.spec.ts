import { describe, expect, it } from 'vitest'
import type { Bid, BidCheck } from '@/shared/api/contract'
import { bid } from '../__fixtures__/builders'
import { reviewCheck } from '../__fixtures__/checks'
import { askedLinks, askedTitle, lotNames, searchLink } from '../asked'
import { createLotPayload, newLotName } from '../newLot'

const guess: BidCheck = {
  state: 'unavailable',
  reason: 'notFound',
  guess: { title: 'Grand Theft Auto VI', type: 'games', year: 2026 },
}
const queued = (message: string, check?: BidCheck): Bid =>
  bid('q-1', 5, { message, ...(check ? { check } : {}) })
const lotLinks = [{ kind: 'gog', url: 'https://www.gog.com/game/x' }]

describe('what a bid asks for', () => {
  it('takes the catalogue title, else AI’s own reading, never while it is checked', () => {
    expect(askedTitle(queued('сталкер', reviewCheck()))?.confirmed).toBe(true)
    expect(askedTitle(queued('гта 6', guess))).toMatchObject({
      title: 'Grand Theft Auto VI',
      confirmed: false,
    })
    expect(askedTitle(queued('гта 6', { state: 'checking' }))).toBeUndefined()
    expect(askedTitle(queued('гта 6'))).toBeUndefined()
  })

  it('looks for a lot by the message on one line, then by the title', () => {
    expect(lotNames(queued(' гта\n 6 ', guess))).toEqual(['гта 6', 'Grand Theft Auto VI'])
    expect(lotNames(queued(''))).toEqual([])
  })

  it('names a new lot after the reading, without claiming a catalogue title', () => {
    const asked = queued('закинь на гта 6', guess)
    expect(newLotName(asked)).toBe('Grand Theft Auto VI')
    expect(createLotPayload(asked, 'Grand Theft Auto VI')).toEqual({
      bidId: 'q-1',
      name: 'Grand Theft Auto VI',
    })
  })
})

describe('links of a bid', () => {
  it('prefers the title’s own, then the lot’s, then a search', () => {
    const own = askedLinks(queued('сталкер', reviewCheck()), lotLinks, 'games')
    expect(own.search).toBe(false)
    expect(own.links[0]?.kind).toBe('steam')
    expect(askedLinks(queued('гта 6', guess), lotLinks, 'games')).toEqual({
      links: lotLinks,
      search: false,
    })
    expect(askedLinks(queued('гта 6', guess), [], 'games')).toEqual({
      links: [
        {
          kind: 'steam',
          url: 'https://store.steampowered.com/search/?term=Grand%20Theft%20Auto%20VI',
        },
      ],
      search: true,
    })
    expect(askedLinks(queued('a&b=c#d'), undefined, 'games').links[0]?.url).toBe(
      'https://store.steampowered.com/search/?term=a%26b%3Dc%23d',
    )
  })

  it('searches by the type of the title, and not for types without a catalogue', () => {
    expect(searchLink('movies', 'Dune')?.kind).toBe('imdb')
    expect(searchLink('anime', 'Berserk')?.kind).toBe('mal')
    expect(searchLink('videos', 'x')).toBeUndefined()
    expect(searchLink('games', '  ')).toBeUndefined()
    expect(searchLink('games', '😀'.repeat(200))?.url).toContain('%F0%9F%98%80')
  })
})
