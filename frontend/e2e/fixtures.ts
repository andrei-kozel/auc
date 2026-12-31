/**
 * What the mocked API answers in the layout suite: the unit tests' fixtures (typed from the
 * generated DTOs) stretched with the longest names, nicknames and amounts the product allows,
 * because short ones always fit.
 */
import type {
  AdminMe,
  AdminPrivacyRequest,
  AdminPrivacyRequests,
  AdminReportGroups,
  AdminUser,
  AdminUserList,
  AuctionState,
  AuctionSummary,
  AuditList,
  Bid,
  BidCheck,
  DashboardLots,
  EventLog,
  IntegrationList,
  Me,
  Moderating,
  ModeratingList,
  ModeratorList,
  OwnWheel,
  PrivacyStatus,
  PublicClientConfig,
  PublicLive,
  PublicRedactionList,
  PublicSettings,
  ViewerSearch,
} from '@/shared/api/generated/dto'
import {
  historyLot,
  publicAuction,
  publicAuctionDetail,
  publicAuctionList,
  publicLive,
  publicParticipants,
  publicPopularLots,
  publicStreamer,
} from '@/features/public/__fixtures__/public'
import {
  dashboardLots,
  dashboardSummary,
  dashboardViewers,
  dashboardWinners,
  viewerBid,
  viewerProfile,
  viewerSearch,
  viewerStat,
} from '@/features/dashboard/__fixtures__/dashboard'
import { aiRules, aiSettings, aiStatus } from '@/features/ai/__fixtures__/ai'
import { adminFeatures, adminImport } from '@/admin/__fixtures__/features'
import {
  checkItem,
  rejectedCheck,
  reviewCheck,
  unsureCheck,
} from '@/features/auction/__fixtures__/checks'
import { rewardSet } from '@/features/integrations/__fixtures__/integrations'
import { moderating } from '@/features/moderation/__fixtures__/moderating'
import { bid, lot, meta, sampleState, spin, T0_MS } from '@/features/auction/__fixtures__/builders'
import { presetPermissions } from '@/features/moderators/presets'
import { defaultSettings } from '@/features/settings/store'
import type { ApiRoutes } from './mockApi'

/** 25 characters, the longest a handle may be. */
export const handle = 'the_longest_handle_on_auc'
const longName =
  'The Lord of the Rings: The Return of the King — Extended Edition (2003), subtitles'
const longWord = 'Donaudampfschifffahrtselektrizitätenhauptbetriebswerkbauunterbeamten'
/** 40 characters, the longest name of a custom auction type. */
const longType = 'Настольные_и_компьютерные_игры_с_друзьям'
const longNick = 'xX_the_viewer_with_a_very_long_nickname_and_no_spaces_at_all_Xx1'
const russianName = 'Очень длинное название аукциона про настольные и компьютерные игры'
const big = 1_234_567_890

const config: PublicClientConfig = { turnstileSiteKey: 'test-key' }
const steam = [
  { kind: 'steam', url: 'https://store.steampowered.com/app/632470/' },
  { kind: 'other', url: 'https://example.com/a/very/long/address/of/some/lot' },
]

// ── Public pages ──

const chances = { total: big, chanceBp: 10_000 }
export const publicAuctionId = 'a-1'

const live: PublicLive = publicLive({
  lots: [
    { number: 1203, name: longName, links: steam, exclusive: 'xbox', ...chances },
    {
      number: 1,
      name: longWord,
      links: [],
      exclusive: 'playstation',
      total: 4600,
      chanceBp: 1,
    },
    { number: 2, name: russianName, links: [], total: 12, chanceBp: 4600 },
  ],
  moreLots: 1_900,
})
if (live.auction) live.auction.name = russianName

const publicBase = `GET /api/public/s/${handle}`
export const publicRoutes: ApiRoutes = {
  'GET /api/public/config': config,
  [publicBase]: publicStreamer({ handle, displayName: handle, showTotals: true }),
  [`${publicBase}/auctions`]: publicAuctionList({
    items: [
      publicAuction({
        name: longName,
        winner: { lotNumber: 1203, name: longWord, method: 'wheel', chanceBp: 3125 },
        participantCount: 12_345,
        lotCount: 2_000,
      }),
      publicAuction({ id: 'a-2', name: russianName, typeLabel: longType, type: 'custom:c1' }),
      ...publicAuctionList().items,
    ],
    nextCursor: 'more',
  }),
  [`${publicBase}/participants`]: publicParticipants({
    items: [
      { nickname: longNick, bids: 123_456, auctions: 1_234, wins: 321 },
      ...publicParticipants().items,
    ],
  }),
  [`${publicBase}/lots`]: publicPopularLots({
    items: [
      { name: longName, type: 'games', links: steam, auctions: 1_234, bidders: 5_678, wins: 1 },
      { name: longWord, type: 'games', links: [], auctions: 9, bidders: 31, wins: 0 },
      ...publicPopularLots().items,
    ],
  }),
  [`${publicBase}/auctions/${publicAuctionId}`]: publicAuctionDetail({
    name: russianName,
    type: 'custom:c1',
    typeLabel: longType,
    winner: { lotNumber: 1203, name: longWord, method: 'wheel', chanceBp: 3125 },
    totalsHidden: false,
    lots: [
      historyLot({
        number: 1203,
        name: longWord,
        links: steam,
        contributors: [longNick, 'viewer_one', longNick, 'kira_m'],
        ...chances,
      }),
      ...publicAuctionDetail().lots,
      historyLot({ number: 4, name: longName, place: 4, won: false, ...chances }),
    ],
  }),
  [`${publicBase}/live`]: live,
}

export const privacyStatus: PrivacyStatus = {
  kind: 'erasure',
  status: 'done',
  createdAt: '2026-12-01T10:00:00Z',
  closedAt: '2026-12-09T10:00:00Z',
}
export const privacyRoutes: ApiRoutes = {
  'GET /api/public/config': config,
  'POST /api/v1/privacy-requests/status': privacyStatus,
}

// ── Signed-in pages ──

const streamer: Me = {
  user: { id: 'u-1', displayName: handle, role: 'user' },
  streamer: { handle: 'me_streaming' },
}
const integrations: IntegrationList = {
  items: [
    {
      provider: 'twitch',
      connected: true,
      status: 'active',
      login: 'me_streaming',
      listening: true,
      version: 1,
      unsettled: 0,
    },
  ],
}

export const viewerId = 'p-long'

const lots: DashboardLots = {
  items: dashboardLots().items.flatMap((row, i) => [
    { ...row, key: `long-${i}`, name: i ? longWord : longName, amount: big, bidders: 12_345 },
    row,
  ]),
}
const search: ViewerSearch = viewerSearch()

const dashboardRoutes: ApiRoutes = {
  'GET /api/v1/dashboard/summary': dashboardSummary({
    totals: {
      points: big,
      channelPoints: big - 1_000,
      donations: 900,
      manual: 100,
      money: [
        { currency: 'EUR', amount: 318_000_00 },
        { currency: 'RUB', amount: 98_765_432_10 },
        { currency: 'USD', amount: 1_234_567_89 },
      ],
    },
    activeViewers: 1_234_567,
  }),
  'GET /api/v1/dashboard/viewers': dashboardViewers([
    viewerStat(longNick, { amount: big, bids: 123_456, auctions: 1_234, wins: 321 }),
    ...dashboardViewers().items,
  ]),
  'GET /api/v1/dashboard/lots': lots,
  'GET /api/v1/dashboard/winners': dashboardWinners({
    items: [
      {
        auctionId: 'a-9',
        auctionName: russianName,
        type: 'games',
        lotName: longWord,
        method: 'wheel',
        chanceBp: 3125,
        total: big,
        endedAt: '2026-12-04T22:00:00Z',
      },
      ...dashboardWinners().items,
    ],
    nextCursor: 'more',
  }),
  'GET /api/v1/dashboard/viewers/search': search,
  [`GET /api/v1/dashboard/viewers/${viewerId}`]: viewerProfile({
    participantId: viewerId,
    nickname: longNick,
    amount: big,
    bids: 123_456,
    items: [
      viewerBid({
        auctionName: russianName,
        lotName: longWord,
        lotNumber: 1203,
        amount: big,
        message: `${longWord} ${longName}`,
      }),
      ...viewerProfile().items,
    ],
    nextCursor: 'more',
  }),
}

// The moderated auction: a co-host sees every control there is.
const auctionId = 'auc-1'
const permissions = [...presetPermissions.cohost]
const sample = sampleState()

export const auctionState: AuctionState = {
  ...sample,
  auction: meta({ name: russianName }),
  lots: [
    lot('lot-9', 1203, longWord, [bid('b-90', big, { nickname: longNick })], {
      pinned: true,
      exclusive: 'playstation',
    }),
    ...sample.lots,
    lot('lot-10', 10, longName, [bid('b-91', 77)], { exclusive: 'xbox' }),
  ],
  pending: [
    bid('q-9', big, {
      nickname: longNick,
      message: `${longWord} ${longName}`,
      source: 'donationalerts',
      fromQueue: true,
    }),
    ...sample.pending,
  ],
  viewer: { role: 'moderator', permissions },
  team: [
    { userId: 'u-alice', name: handle, role: 'streamer' },
    { userId: 'u-1', name: longNick, role: 'moderator' },
  ],
}

/** Rules as long as they may be, of both kinds. */
const longRules = aiRules({
  rules: [
    {
      id: 'r1',
      text: `${longWord} ${longName} ${russianName}`.slice(0, 200),
      hard: true,
      weight: 0,
    },
    { id: 'r2', text: 'Проходится быстрее 20 часов', hard: false, weight: 10 },
  ],
})

/** The same auction with a queued bid in every state an AI check can have (M6-07). */
const checkedBid = (id: string, message: string, check: BidCheck): Bid =>
  bid(id, 5000, { nickname: 'viewer42', message, source: 'twitch', fromQueue: true, check })

export const checkedState: AuctionState = {
  ...auctionState,
  pending: [
    checkedBid('c-1', 'сталкер 2 давай', { state: 'checking' }),
    checkedBid('c-2', 'сталкер 2 давай', reviewCheck()),
    checkedBid(
      'c-3',
      longWord,
      reviewCheck({
        item: checkItem({ title: `${longName} ${longWord}`, type: 'movies', exclusive: 'xbox' }),
        candidates: unsureCheck().candidates,
        verdicts: longRules.rules.map((rule) => ({
          ruleId: rule.id,
          text: rule.text,
          hard: rule.hard,
          result: 'fail',
          estimate: true,
          value: 'примерно 40 часов на основной сюжет',
        })),
      }),
    ),
    checkedBid('c-4', 'дюна', unsureCheck()),
    checkedBid('c-5', 'bloodborne плз', rejectedCheck()),
    checkedBid('c-6', 'та самая игра про кота', { state: 'unavailable', reason: 'timeout' }),
    checkedBid('c-7', 'hades', reviewCheck({ route: 'add', score: 9, override: 4 })),
    checkedBid('c-8', 'frieren', {
      state: 'done',
      route: 'links',
      item: checkItem({ title: 'Frieren', type: 'anime', year: 2023, links: steam }),
    }),
    ...auctionState.pending,
  ],
}

const auctionSummary: AuctionSummary = {
  id: auctionId,
  name: russianName,
  type: 'games',
  typeLabel: '',
  status: 'live',
  createdAt: sample.auction.createdAt,
}
const moderated: Moderating = moderating({
  streamerHandle: handle,
  streamerName: handle,
  preset: 'cohost',
  permissions,
  liveAuction: auctionSummary,
})
const moderatingList: ModeratingList = {
  items: [moderated, moderating({ streamerId: 'u-2', streamerHandle: 'bob', streamerName: 'Bob' })],
}

const log: EventLog = {
  items: [
    {
      seq: 12,
      cmdSeq: 12,
      type: 'LotRenamed',
      category: 'lots',
      at: '2026-11-21T19:03:00Z',
      actor: { kind: 'moderator', id: 'u-1' },
      changes: [{ entity: 'lot', id: 'lot-9', field: 'name', from: longName, to: longWord }],
      undoable: true,
    },
    {
      seq: 11,
      cmdSeq: 11,
      type: 'LotRenamed',
      category: 'lots',
      at: '2026-11-21T19:02:00Z',
      actor: { kind: 'streamer', id: 'u-alice' },
      changes: [{ entity: 'lot', id: 'lot-1', field: 'name', from: 'Elden', to: 'Elden Ring' }],
      undoable: true,
      undoneBy: 13,
    },
  ],
  nextBefore: 11,
  people: { 'u-1': longNick, 'u-alice': handle },
  lots: { 'lot-9': { number: 1203, name: longWord }, 'lot-1': { number: 1, name: 'Elden Ring' } },
}

export const signedInRoutes: ApiRoutes = {
  'GET /api/v1/me': streamer,
  'GET /api/v1/settings': defaultSettings(),
  'GET /api/v1/integrations': integrations,
  'GET /api/v1/moderating': moderatingList,
  'GET /api/v1/ai/status': aiStatus(),
  [`GET /api/v1/auctions/${auctionId}`]: auctionState,
  [`GET /api/v1/auctions/${auctionId}/events`]: log,
  ...dashboardRoutes,
}

const moderators: ModeratorList = {
  items: [
    {
      id: 'g-1',
      userId: 'u-2',
      name: longNick,
      status: 'active',
      source: 'invite',
      preset: 'cohost',
      permissions: presetPermissions.cohost,
      version: 1,
    },
  ],
  invites: [],
  limit: 0,
}
const publicSettings: PublicSettings = {
  version: 1,
  private: false,
  showNicknames: true,
  showLiveTotals: true,
  showHistoryTotals: false,
  profanityFilter: true,
}

/** The settings page: everything a streamer with moderators and connected Twitch sees. */
export const settingsRoutes: ApiRoutes = {
  ...signedInRoutes,
  'GET /api/v1/integrations/twitch/rewards': rewardSet(),
  'GET /api/v1/ai/status': aiStatus({ autoRefund: true, used: 12_345, total: 100_000 }),
  'GET /api/v1/ai/settings': aiSettings({ on: true, minAmount: 1_000_000_000, autoRefund: true }),
  'GET /api/v1/ai/rules/games': longRules,
  'GET /api/v1/ai/rules/anime': aiRules({ kind: 'anime', version: 0, rules: [], hash: '' }),
  'GET /api/v1/moderators': moderators,
  'GET /api/v1/public-settings': publicSettings,
  'GET /api/v1/public-redactions': { items: [] } satisfies PublicRedactionList,
}

/** Settings with redemptions that Twitch still has open. */
export const unsettledRoutes: ApiRoutes = {
  ...settingsRoutes,
  'GET /api/v1/integrations': {
    items: integrations.items.map((item) => ({ ...item, unsettled: 683 })),
  } satisfies IntegrationList,
}

const wheelItems = [
  { name: longWord, amount: 3 },
  { name: 'Disco Elysium', amount: 2 },
  { name: 'Hades II', amount: 1 },
]
const ownWheel: OwnWheel = { version: 1, items: wheelItems, spin: null, game: null }

/** The wheel of the streamer's own list, before its first spin. */
export const wheelRoutes: ApiRoutes = {
  ...signedInRoutes,
  'GET /api/v1/auctions/current': { auction: null },
  'GET /api/v1/wheel': ownWheel,
}

/** The same wheel with a finished spin. */
export const spunWheelRoutes: ApiRoutes = {
  ...wheelRoutes,
  'GET /api/v1/wheel': {
    ...ownWheel,
    spin: {
      ...spin(
        wheelItems.map(({ name, amount }) => ({ id: '', name, effective: amount })),
        0,
        { startAtMs: T0_MS - 60_000 },
      ),
      seq: undefined,
    },
  } satisfies OwnWheel,
}

/** A moderator who does not stream: the slim header instead of the navigation rail. */
export const moderatorRoutes: ApiRoutes = {
  ...signedInRoutes,
  'GET /api/v1/me': { ...streamer, streamer: null } satisfies Me,
}

// The streamer's own board, after the auction went from one custom type to another: lots keep the
// type they were added with.
const oldType = 'Настольные игры и головоломки'
const several = (id: string) => [
  bid(`${id}-1`, 900, { nickname: longNick, participantId: 'p-1' }),
  bid(`${id}-2`, 80, { nickname: 'viewer_two', participantId: 'p-2' }),
  bid(`${id}-3`, 20, { nickname: 'viewer_three', participantId: 'p-3' }),
]
const retypedLots = [
  lot('lot-1', 1, longName, several('l1'), { type: 'custom:c-2', exclusive: 'xbox' }),
  lot('lot-2', 2, 'Каркассон', several('l2'), { type: 'custom:type-4' }),
  lot('lot-3', 3, longWord, several('l3'), { type: 'games', pinned: true }),
]
const retypedMeta = meta({ name: russianName, type: 'custom:c-2', typeLabel: longType })

/** The board of the signed-in streamer, with AI results in the queue. */
export const boardState: AuctionState = {
  ...checkedState,
  auction: retypedMeta,
  lots: retypedLots,
  viewer: { role: 'streamer', permissions: [] },
}
export const boardRoutes: ApiRoutes = {
  ...signedInRoutes,
  'GET /api/v1/auctions/current': { auction: auctionSummary },
  'GET /api/v1/settings': {
    ...defaultSettings(),
    auctionTypes: [
      { id: 'type-4', name: oldType },
      { id: 'c-2', name: longType },
    ],
  },
  'GET /api/v1/ai/rules/games': longRules,
  'GET /api/v1/ai/rules/movies': aiRules({ kind: 'movies' }),
  'GET /api/v1/ai/rules/anime': aiRules({ kind: 'anime' }),
}
/** The same auction as its moderator sees it. */
export const moderatedState: AuctionState = {
  ...checkedState,
  auction: retypedMeta,
  lots: retypedLots,
}
/** The same auction in the streamer's history. */
export const historyRoutes: ApiRoutes = {
  ...boardRoutes,
  [`GET /api/v1/auctions/${auctionId}`]: {
    ...boardState,
    auction: {
      ...retypedMeta,
      status: 'ended',
      endedAt: '2026-11-21T22:00:00Z',
      winner: { lotId: 'lot-1', lotName: longName, total: 1000, effective: 1000, method: 'topBid' },
    },
    pending: [],
  } satisfies AuctionState,
  [`GET /api/v1/auctions/${auctionId}/redemptions/preview`]: { count: 0 },
}
export const boardAuctionId = auctionId

export const auctionStates = { [auctionId]: auctionState }
export const checkedStates = { [auctionId]: checkedState }
export const serverTime = T0_MS

// ── Admin ──

const uuid = (n: number) => `0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a${n.toString(16).padStart(2, '0')}`
export const adminUserId = uuid(1)
export const adminRequestId = uuid(2)
const at = '2026-12-04T22:00:00Z'
const reason = 'Asked for by e-mail on 4 December; checked with the streamer first'

const adminMe: AdminMe = { userId: uuid(9), name: handle, sessionAgeS: 30 }
const adminUser: AdminUser = {
  id: adminUserId,
  handle,
  displayName: longNick,
  twitchId: '1234567890',
  role: 'admin',
  createdAt: at,
  blockedAt: at,
  blockedReason: reason,
  plan: { plan: 'pro', source: 'trial', until: at },
  logins: [
    {
      provider: 'twitch',
      providerUserId: '1234567890',
      displayName: longNick,
      linkedAt: at,
      lastLoginAt: at,
    },
  ],
  sessions: { app: 3, admin: 1 },
  liveAuctionId: uuid(3),
  endedAuctions: 1_234,
  moderatorOf: [{ id: uuid(4), handle: 'bob_streams', displayName: 'Bob' }],
  moderators: [{ id: uuid(5), displayName: longNick }],
  integrations: [{ provider: 'twitch', status: 'needs_reauth' }],
  overrides: [
    {
      id: uuid(6),
      userId: adminUserId,
      kind: 'trial',
      plan: 'pro',
      startsAt: at,
      expiresAt: at,
      reason,
      createdAt: at,
    },
  ],
  reports: { open: 2, total: 12 },
}
const adminUsers: AdminUserList = {
  items: [adminUser, { ...adminUser, id: uuid(7), handle: undefined, blockedAt: undefined }],
}
const reports: AdminReportGroups = {
  groups: [
    {
      key: 'g-1',
      handle,
      targetKind: 'nickname',
      targetText: longNick,
      count: 12,
      categories: { offensive: 10, impersonation: 2 },
      firstAt: at,
      lastAt: at,
      reportIds: [uuid(10), uuid(11)],
    },
  ],
  nextCursor: 'more',
}
const privacyRequest: AdminPrivacyRequest = {
  id: adminRequestId,
  kind: 'erasure',
  status: 'open',
  handles: [handle, 'bob_streams'],
  nicknames: [longNick],
  details: `${longWord} ${longName}`,
  twitchUserId: '1234567890',
  createdAt: at,
  candidates: [
    {
      participantId: uuid(12),
      handle,
      source: 'twitch',
      nickname: longNick,
      erased: false,
      identityMatch: true,
      bids: 1_234,
      firstAt: at,
      lastAt: at,
    },
  ],
}
const privacyRequests: AdminPrivacyRequests = { items: [privacyRequest], nextCursor: 'more' }
const audit: AuditList = {
  items: [
    {
      id: 1,
      adminId: uuid(9),
      action: 'privacy_request.execute',
      targetKind: 'privacy_request',
      targetId: adminRequestId,
      reason,
      summary: { participants: 12, handles: [handle] },
      at,
    },
  ],
  nextCursor: 'more',
}

export const adminRoutes: ApiRoutes = {
  'GET /admin/api/me': adminMe,
  'GET /admin/api/users': adminUsers,
  [`GET /admin/api/users/${adminUserId}`]: adminUser,
  'GET /admin/api/reports': reports,
  'GET /admin/api/privacy-requests': privacyRequests,
  [`GET /admin/api/privacy-requests/${adminRequestId}`]: privacyRequest,
  'GET /admin/api/audit': audit,
  'GET /admin/api/features': adminFeatures({
    features: [
      { name: 'ai', on: true, changedAt: at, changedBy: longNick },
      { name: 'aiAutoRefund', on: false },
    ],
    spentTodayMicros: 123_400,
    imports: [
      adminImport('wikidata', {
        state: 'running',
        done: 123_456,
        total: 1_395_475,
        titles: 98_765,
      }),
      adminImport('steam', { ready: false, finishedAt: at, titles: 12_345 }),
    ],
  }),
}
