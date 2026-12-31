import type { AdminFeatures, AdminImport } from '@/shared/api/generated/dto'

export function adminImport(source: string, overrides: Partial<AdminImport> = {}): AdminImport {
  return { source, ready: true, state: 'idle', done: 0, total: 0, titles: 0, ...overrides }
}

export function adminFeatures(overrides: Partial<AdminFeatures> = {}): AdminFeatures {
  return {
    features: [
      { name: 'ai', on: true, changedAt: '2026-12-31T10:00:00Z', changedBy: 'Andrei' },
      { name: 'aiAutoRefund', on: false },
    ],
    providers: ['anthropic', 'openai'],
    spentTodayMicros: 1_250_000,
    dailyCapMicros: 5_000_000,
    imports: [adminImport('wikidata'), adminImport('steam')],
    ...overrides,
  }
}
