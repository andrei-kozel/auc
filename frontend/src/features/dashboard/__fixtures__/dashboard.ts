import type {
  DashboardLots,
  DashboardSummary,
  DashboardViewers,
  DashboardWinners,
  ViewerBid,
  ViewerProfile,
  ViewerSearch,
  ViewerStat,
} from '@/shared/api/generated/dto'

/** Dashboard fixtures typed from the generated DTOs (m5-design §5.3). */

export function dashboardSummary(overrides: Partial<DashboardSummary> = {}): DashboardSummary {
  return {
    range: {
      from: '2026-09-11T00:00:00Z',
      to: '2026-12-10T00:00:00Z',
      tz: 'UTC',
      bucket: 'week',
    },
    auctions: {
      total: 9,
      byType: [
        { type: 'games', count: 5 },
        { type: 'movies', count: 3 },
        { type: 'custom:c1', count: 1 },
      ],
      series: [
        {
          start: '2026-11-16',
          count: 4,
          byType: [
            { type: 'games', count: 3 },
            { type: 'movies', count: 1 },
          ],
        },
        { start: '2026-11-23', count: 0, byType: [] },
        {
          start: '2026-11-30',
          count: 5,
          byType: [
            { type: 'games', count: 2 },
            { type: 'movies', count: 2 },
            { type: 'custom:c1', count: 1 },
          ],
        },
      ],
    },
    totals: {
      points: 124_000,
      channelPoints: 80_000,
      donations: 40_000,
      manual: 4_000,
      money: [{ currency: 'EUR', amount: 318_000 }],
    },
    activeViewers: 2410,
    activity: {
      days: [
        { date: '2026-11-20', bids: 120 },
        { date: '2026-11-27', bids: 80 },
        { date: '2026-12-04', bids: 150 },
        { date: '2026-12-06', bids: 30 },
      ],
      weekdays: [0, 0, 0, 0, 350, 30, 0],
    },
    ...overrides,
  }
}

export function viewerStat(nickname: string, overrides: Partial<ViewerStat> = {}): ViewerStat {
  return {
    participantId: `p-${nickname}`,
    nickname,
    source: 'twitch',
    amount: 58_200,
    bids: 214,
    auctions: 12,
    wins: 6,
    longestStreak: 12,
    currentStreak: 4,
    ...overrides,
  }
}

export function dashboardViewers(items?: ViewerStat[]): DashboardViewers {
  return {
    items: items ?? [
      viewerStat('viewer_one'),
      viewerStat('night_owl_ru', { amount: 47_900, bids: 188, wins: 3, currentStreak: 0 }),
      viewerStat('kira_m', { amount: 41_300, bids: 160, wins: 5, source: 'donationalerts' }),
    ],
  }
}

export function dashboardLots(type = 'games'): DashboardLots {
  return {
    items:
      type === 'games'
        ? [
            {
              key: 'k1',
              name: 'Elden Ring',
              type,
              links: [{ kind: 'steam', url: 'https://store.steampowered.com/app/1245620/' }],
              auctions: 14,
              bidders: 96,
              amount: 61_400,
              wins: 1,
            },
            {
              key: 'k2',
              name: 'Hades II',
              type,
              links: [],
              auctions: 9,
              bidders: 74,
              amount: 47_100,
              wins: 0,
            },
          ]
        : [],
  }
}

export function dashboardWinners(overrides: Partial<DashboardWinners> = {}): DashboardWinners {
  return {
    items: [
      {
        auctionId: 'a-1',
        auctionName: 'Friday games night',
        type: 'games',
        lotName: 'Disco Elysium',
        method: 'wheel',
        chanceBp: 3125,
        total: 5400,
        endedAt: '2026-12-04T22:00:00Z',
      },
      {
        auctionId: 'a-2',
        auctionName: 'Movie night',
        type: 'movies',
        lotName: 'The Thing (1982)',
        method: 'topBid',
        total: 4200,
        endedAt: '2026-11-30T22:00:00Z',
      },
    ],
    ...overrides,
  }
}

export function viewerSearch(): ViewerSearch {
  return {
    items: [
      { participantId: 'p-kira_m', nickname: 'kira_m', source: 'twitch' },
      { participantId: 'p-kirill', nickname: 'Kirill', source: 'donationalerts' },
    ],
  }
}

export function viewerBid(overrides: Partial<ViewerBid> = {}): ViewerBid {
  return {
    auctionId: 'a-1',
    auctionName: 'Friday games night',
    auctionHidden: false,
    endedAt: '2026-12-04T22:00:00Z',
    lotNumber: 3,
    lotName: 'Disco Elysium',
    amount: 300,
    source: 'twitch',
    createdAt: '2026-12-04T21:10:00Z',
    message: 'Disco please!',
    messageExpired: false,
    ...overrides,
  }
}

export function viewerProfile(overrides: Partial<ViewerProfile> = {}): ViewerProfile {
  return {
    participantId: 'p-kira_m',
    nickname: 'kira_m',
    source: 'twitch',
    erased: false,
    firstBidAt: '2025-03-02T20:00:00Z',
    lastBidAt: '2026-12-04T21:10:00Z',
    amount: 41_300,
    bids: 160,
    auctions: 24,
    wins: 5,
    items: [
      viewerBid(),
      viewerBid({
        auctionId: 'a-0',
        auctionName: 'Old stream',
        auctionHidden: true,
        lotNumber: 1,
        lotName: 'Frieren',
        amount: 2000,
        createdAt: '2025-10-01T20:00:00Z',
        message: undefined,
        messageExpired: true,
      }),
    ],
    ...overrides,
  }
}
