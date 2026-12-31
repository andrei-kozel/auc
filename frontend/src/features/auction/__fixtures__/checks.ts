/** AI checks for tests and the layout suite (M6-07): one of every state a queued bid can show. */
import type { BidCheck, CheckItem } from '@/shared/api/contract'

export function checkItem(overrides: Partial<CheckItem> = {}): CheckItem {
  return {
    id: 'w-stalker2',
    title: 'S.T.A.L.K.E.R. 2: Heart of Chornobyl',
    type: 'games',
    year: 2024,
    links: [
      { kind: 'steam', url: 'https://store.steampowered.com/app/1643320/' },
      { kind: 'epic', url: 'https://store.epicgames.com/p/stalker-2' },
      { kind: 'gog', url: 'https://www.gog.com/game/stalker_2' },
    ],
    ...overrides,
  }
}

export function reviewCheck(overrides: Partial<BidCheck> = {}): BidCheck {
  return {
    state: 'done',
    route: 'review',
    score: 5,
    item: checkItem(),
    verdicts: [
      { ruleId: 'r1', text: 'Available on Steam', hard: true, result: 'pass' },
      { ruleId: 'r2', text: 'Prefer singleplayer', result: 'partly' },
      {
        ruleId: 'r3',
        text: 'Shorter than 20 h',
        result: 'fail',
        estimate: true,
        value: 'about 40 h',
      },
      { ruleId: 'r4', text: 'No jump scares', result: 'unknown', estimate: true },
    ],
    rulesHash: 'hash-1',
    ...overrides,
  }
}

export function rejectedCheck(overrides: Partial<BidCheck> = {}): BidCheck {
  return reviewCheck({
    route: 'rejected',
    score: 1,
    item: checkItem({
      id: 'w-bloodborne',
      title: 'Bloodborne',
      year: 2015,
      links: [],
      exclusive: 'playstation',
    }),
    verdicts: [{ ruleId: 'r1', text: 'Available on Steam', hard: true, result: 'fail' }],
    ...overrides,
  })
}

/** AI was not sure: no title taken, two to pick from. */
export function unsureCheck(overrides: Partial<BidCheck> = {}): BidCheck {
  return {
    state: 'done',
    route: 'review',
    candidates: [
      checkItem({ id: 'w-dune-1984', title: 'Dune', type: 'movies', year: 1984, links: [] }),
      checkItem({
        id: 'w-dune-2021',
        title: 'Dune: Part One',
        type: 'movies',
        year: 2021,
        links: [],
      }),
    ],
    ...overrides,
  }
}
