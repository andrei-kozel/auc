/** Builders for integration and reward shapes (m3-design §7.2) used by tests. */
import type { Integration, TwitchRewards } from '@/shared/api/contract'

export function twitchItem(overrides: Partial<Integration> = {}): Integration {
  return {
    provider: 'twitch',
    connected: true,
    status: 'active',
    login: 'carlic_live',
    listening: true,
    version: 1,
    unsettled: 0,
    ...overrides,
  }
}

/** The decided default set (§11, decision 6) as the server returns it. */
export function rewardSet(overrides: Partial<TwitchRewards> = {}): TwitchRewards {
  const prefix = overrides.prefix ?? 'Auction'
  return {
    version: 1,
    prefix,
    inputRequired: true,
    prompt: 'Write the lot name',
    bindToTimer: true,
    rewards: [100, 500, 1000, 5000].map((cost) => ({
      cost,
      color: '#9147FF',
      title: `${prefix} ${cost}`,
      state: 'ok',
      enabled: true,
      paused: true,
    })),
    ...overrides,
  }
}
