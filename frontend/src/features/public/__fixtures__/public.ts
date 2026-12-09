/**
 * Public-page fixtures typed from the generated DTOs (m5-design §3.6), for tests and until the
 * real endpoints land (M5 PRs 7 and 14). Shapes only: no amount, message or id beyond what the
 * DTOs carry.
 */
import type {
  PublicAuctionDetail,
  PublicAuctionList,
  PublicAuctionSummary,
  PublicHistoryLot,
  PublicLive,
  PublicParticipantList,
  PublicPopularLots,
  PublicStreamer,
} from '@/shared/api/generated/dto'

export function publicStreamer(overrides: Partial<PublicStreamer> = {}): PublicStreamer {
  return {
    handle: 'carlic_live',
    displayName: 'Carlic',
    private: false,
    showNicknames: true,
    showTotals: false,
    ...overrides,
  }
}

export function publicAuction(overrides: Partial<PublicAuctionSummary> = {}): PublicAuctionSummary {
  return {
    id: 'a-1',
    name: 'Friday games night',
    type: 'games',
    typeLabel: '',
    endedAt: '2026-11-14T22:10:00Z',
    durationMs: (2 * 60 + 10) * 60_000,
    lotCount: 42,
    participantCount: 127,
    winner: { lotNumber: 3, name: 'Disco Elysium', method: 'wheel' },
    ...overrides,
  }
}

export function publicAuctionList(overrides: Partial<PublicAuctionList> = {}): PublicAuctionList {
  return {
    items: [
      publicAuction(),
      publicAuction({
        id: 'a-2',
        name: 'Movie night',
        type: 'movies',
        endedAt: '2026-11-10T21:00:00Z',
        durationMs: 85 * 60_000,
        lotCount: 12,
        participantCount: 84,
        winner: { lotNumber: 1, name: 'The Thing (1982)', method: 'topBid' },
      }),
      publicAuction({
        id: 'a-3',
        name: 'Quiet stream',
        type: 'custom:c1',
        typeLabel: 'Board games',
        endedAt: '2026-11-03T20:00:00Z',
        durationMs: 55 * 60_000,
        lotCount: 0,
        participantCount: 0,
        winner: undefined,
      }),
    ],
    ...overrides,
  }
}

export function historyLot(overrides: Partial<PublicHistoryLot> = {}): PublicHistoryLot {
  return {
    number: 3,
    name: 'Disco Elysium',
    type: 'games',
    links: [{ kind: 'steam', url: 'https://store.steampowered.com/app/632470/' }],
    contributors: ['harry_du_bois', 'viewer_one', 'kira_m'],
    place: 1,
    won: true,
    bidderCount: 6,
    ...overrides,
  }
}

export function publicAuctionDetail(
  overrides: Partial<PublicAuctionDetail> = {},
): PublicAuctionDetail {
  return {
    ...publicAuction(),
    lots: [
      historyLot(),
      historyLot({
        number: 1,
        name: 'Elden Ring',
        links: [],
        contributors: ['viewer_one', 'night_owl_ru'],
        place: 2,
        won: false,
        bidderCount: 5,
      }),
      historyLot({
        number: 2,
        name: '',
        nameHidden: true,
        links: [],
        contributors: [],
        place: 3,
        won: false,
        bidderCount: 1,
      }),
    ],
    totalsHidden: true,
    nicknamesHidden: false,
    ...overrides,
  }
}

export function publicParticipants(
  overrides: Partial<PublicParticipantList> = {},
): PublicParticipantList {
  return {
    hidden: false,
    items: [
      { nickname: 'viewer_one', bids: 214, auctions: 31, wins: 4 },
      { nickname: 'night_owl_ru', bids: 188, auctions: 29, wins: 2 },
      { nickname: 'kira_m', bids: 160, auctions: 24, wins: 0 },
    ],
    ...overrides,
  }
}

export function publicPopularLots(overrides: Partial<PublicPopularLots> = {}): PublicPopularLots {
  return {
    type: 'games',
    items: [
      {
        name: 'Elden Ring',
        type: 'games',
        links: [{ kind: 'steam', url: 'https://store.steampowered.com/app/1245620/' }],
        auctions: 14,
        bidders: 52,
        wins: 0,
      },
      {
        name: 'Disco Elysium',
        type: 'games',
        links: [],
        auctions: 9,
        bidders: 31,
        wins: 1,
      },
    ],
    ...overrides,
  }
}

export function publicLive(overrides: Partial<PublicLive> = {}): PublicLive {
  return {
    state: 'live',
    serverTimeMs: Date.parse('2026-11-14T21:00:00Z'),
    seq: 41,
    auction: {
      id: 'a-live',
      name: 'Friday games night',
      type: 'games',
      typeLabel: '',
      createdAt: '2026-11-14T20:00:00Z',
    },
    timer: {
      state: 'running',
      endsAtMs: Date.parse('2026-11-14T21:05:00Z'),
      remainingMs: 0,
      runMs: 0,
      runningSinceMs: Date.parse('2026-11-14T20:55:00Z'),
    },
    lots: [
      { number: 3, name: 'Disco Elysium', links: [], total: 5400, chanceBp: 5400 },
      { number: 1, name: 'Elden Ring', links: [], total: 4600, chanceBp: 4600 },
    ],
    moreLots: 0,
    totalsHidden: false,
    chancesHidden: false,
    ...overrides,
  }
}

export const publicLiveNone = (): PublicLive => ({
  state: 'none',
  serverTimeMs: Date.parse('2026-11-14T21:00:00Z'),
  lots: [],
  moreLots: 0,
  totalsHidden: false,
  chancesHidden: false,
})
