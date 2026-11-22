import { describe, expect, it } from 'vitest'
import {
  draftFrom,
  newRow,
  nextCost,
  parseCost,
  retiringRewards,
  titleOf,
  toWrite,
  validateDraft,
  type RewardDraft,
} from '../rewards'
import { rewardSet } from '../__fixtures__/integrations'

function draft(overrides: Partial<RewardDraft> = {}): RewardDraft {
  return {
    prefix: 'Auction',
    inputRequired: true,
    prompt: 'Write the lot name',
    bindToTimer: true,
    rows: [newRow('100'), newRow('500')],
    ...overrides,
  }
}

describe('reward set rules (M3-02, m3-design §5.4)', () => {
  it('reads costs with group separators and refuses anything else', () => {
    expect(parseCost('1 000')).toBe(1000)
    expect(parseCost('5,000')).toBe(5000)
    expect(parseCost('1.000.000')).toBe(1_000_000)
    expect(parseCost('1 000 000')).toBe(1_000_000)
    // A decimal is refused, never read as a bigger whole number (review N2).
    expect(parseCost('1.5')).toBeNull()
    expect(parseCost('1,5')).toBeNull()
    expect(parseCost('1,50')).toBeNull()
    expect(parseCost('1,000.5')).toBeNull()
    expect(parseCost('1,000.000')).toBeNull()
    expect(parseCost('1000000000')).toBe(1_000_000_000)
    expect(parseCost('1000000001')).toBeNull()
    expect(parseCost('0')).toBeNull()
    expect(parseCost('-5')).toBeNull()
    expect(parseCost('12a')).toBeNull()
    expect(parseCost('')).toBeNull()
  })

  it('titles are the trimmed prefix, a space and the plain cost', () => {
    expect(titleOf('  Auction ', 1000)).toBe('Auction 1000')
  })

  it('accepts the default set', () => {
    expect(validateDraft(draftFrom(rewardSet())).ok).toBe(true)
  })

  it('refuses a prefix over 30 characters, counted in characters like the server', () => {
    expect(validateDraft(draft({ prefix: 'x'.repeat(41) })).prefix?.key).toBe(
      'twitchRewards.tooLong',
    )
    expect(validateDraft(draft({ prefix: 'Б'.repeat(30) })).ok).toBe(true)
    // The longest legal title: 30 + 1 + 10 digits = 41 characters.
    const row = newRow('1000000000')
    expect(validateDraft(draft({ prefix: 'Б'.repeat(30), rows: [row] })).rows[row.key]).toBe(
      undefined,
    )
  })

  it('requires distinct costs, a prefix and a prompt when a message is required', () => {
    const a = newRow('100')
    const b = newRow('100')
    const result = validateDraft(draft({ prefix: ' ', prompt: '', rows: [a, b] }))
    expect(result.ok).toBe(false)
    expect(result.prefix?.key).toBe('twitchRewards.prefixRequired')
    expect(result.prompt?.key).toBe('twitchRewards.promptRequired')
    expect(result.rows[a.key]?.cost?.key).toBe('twitchRewards.costDuplicate')
    expect(result.rows[b.key]?.cost?.key).toBe('twitchRewards.costDuplicate')
    expect(validateDraft(draft({ inputRequired: false, prompt: '' })).ok).toBe(true)
  })

  it('counts the prompt in characters like the server (emoji are one each; review N1)', () => {
    expect(validateDraft(draft({ prompt: '🎮'.repeat(200) })).prompt).toBeUndefined()
    expect(validateDraft(draft({ prompt: '🎮'.repeat(201) })).prompt?.key).toBe(
      'twitchRewards.tooLong',
    )
  })

  it('needs at least one and at most 20 rewards', () => {
    expect(validateDraft(draft({ rows: [] })).ok).toBe(false)
    const many = Array.from({ length: 21 }, (_, i) => newRow(String(i + 1)))
    expect(validateDraft(draft({ rows: many })).set?.key).toBe('twitchRewards.maxRewards')
  })

  it('sends trimmed text, numeric costs in order and upper-case colours', () => {
    const body = toWrite(
      4,
      draft({ prefix: ' Bid ', prompt: ' Lot? ', rows: [newRow('5 000', '#ff0000'), newRow('7')] }),
    )
    expect(body).toEqual({
      version: 4,
      prefix: 'Bid',
      inputRequired: true,
      prompt: 'Lot?',
      bindToTimer: true,
      rewards: [
        { cost: 5000, color: '#FF0000' },
        { cost: 7, color: '#9147FF' },
      ],
    })
  })

  it('keeps retiring rewards out of the editable set', () => {
    const set = rewardSet()
    set.rewards.push({
      cost: 25_000,
      color: '#FF0000',
      title: 'Auction 25000',
      state: 'retiring',
      enabled: false,
      paused: true,
    })
    expect(draftFrom(set).rows.map((r) => r.cost)).toEqual(['100', '500', '1000', '5000'])
    expect(retiringRewards(set).map((r) => r.cost)).toEqual([25_000])
  })

  it('an added row doubles the largest cost, capped and distinct (review L33)', () => {
    expect(nextCost([])).toBe(100)
    expect(nextCost([newRow('abc')])).toBe(100)
    expect(nextCost([newRow('100'), newRow('500')])).toBe(1000)
    expect(nextCost([newRow('600000000')])).toBe(1_000_000_000)
    expect(nextCost([newRow('1000000000'), newRow('999999999')])).toBe(999_999_998)
  })
})
