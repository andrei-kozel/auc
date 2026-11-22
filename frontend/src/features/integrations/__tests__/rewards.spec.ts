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

  it('refuses the characters the server refuses in the prefix and the prompt (review L33)', () => {
    const prefixKey = (prefix: string) => validateDraft(draft({ prefix })).prefix?.key
    const promptKey = (prompt: string) => validateDraft(draft({ prompt })).prompt?.key
    // Prefix: control characters (C0, DEL, C1) and bidi overrides/isolates, as CleanText.
    const badPrefixes = [
      'Auc\ttion',
      'Auc\u0000',
      'Auc\u007f',
      'Auc\u0085x',
      'A\u202eB',
      'A\u2068B',
    ]
    expect(badPrefixes.map(prefixKey)).toEqual(badPrefixes.map(() => 'twitchRewards.invalidChars'))
    // Only invisible format characters: empty to the server.
    expect(prefixKey('\u200b\u200d')).toBe('twitchRewards.prefixRequired')
    // Fine: surrounding spaces are trimmed, a joiner inside an emoji is a format character.
    expect(prefixKey('  Auction  ')).toBeUndefined()
    expect(prefixKey('👩\u200d💻 Auction')).toBeUndefined()
    // Prompt: C0 and DEL only; the server takes bidi characters and C1 there.
    const badPrompts = ['Write\nthe lot', 'Write\tthe lot', 'Lot\u007f']
    expect(badPrompts.map(promptKey)).toEqual(badPrompts.map(() => 'twitchRewards.invalidChars'))
    expect(promptKey('Lot \u202eB')).toBeUndefined()
    expect(promptKey('  Write the lot  ')).toBeUndefined()
    // Even when no message is required, the prompt is checked (the server always checks it).
    expect(validateDraft(draft({ inputRequired: false, prompt: 'a\u0001' })).ok).toBe(false)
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
