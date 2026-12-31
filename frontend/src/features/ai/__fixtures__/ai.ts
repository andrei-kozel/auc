import type { AIRules, AISettings, AIStatus } from '@/shared/api/generated/dto'

export function aiStatus(overrides: Partial<AIStatus> = {}): AIStatus {
  return {
    available: true,
    inPlan: true,
    autoRefund: false,
    used: 120,
    total: 1000,
    resetsAt: '2027-01-01T12:00:00Z',
    ...overrides,
  }
}

export function aiSettings(overrides: Partial<AISettings> = {}): AISettings {
  return {
    version: 3,
    on: false,
    addFrom: 7,
    rejectUpTo: 3,
    minAmount: 0,
    autoRefund: false,
    ...overrides,
  }
}

export function aiRules(overrides: Partial<AIRules> = {}): AIRules {
  return {
    kind: 'games',
    version: 2,
    rules: [
      { id: 'r1', text: 'Available on Steam', hard: true, weight: 0 },
      { id: 'r2', text: 'Shorter than 20 h', hard: false, weight: 7 },
    ],
    hash: 'hash-1',
    ...overrides,
  }
}
