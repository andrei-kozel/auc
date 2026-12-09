import type { Moderating } from '@/shared/api/contract'

/** One row of `GET /moderating` (m4-design §7.2): Alice, a Helper grant, no live auction. */
export function moderating(overrides: Partial<Moderating> = {}): Moderating {
  return {
    streamerId: 'u-alice',
    streamerHandle: 'alice',
    streamerName: 'Alice',
    preset: 'helper',
    permissions: ['placeBids', 'editLots', 'viewAmounts', 'groupLots'],
    liveAuction: null,
    display: { hideAmounts: false, showChances: true, pinning: true },
    ...overrides,
  }
}
