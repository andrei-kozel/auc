/** The rule editor's draft and its limits (M6-05, m6-design §6); the server checks them again. */
import type { AIRule, AIRules } from '@/shared/api/generated/dto'
import { newClientCmdId } from '@/features/auction/commands'

export const AIKinds = ['games', 'movies', 'series', 'anime'] as const
export type AIKind = (typeof AIKinds)[number]

export const MaxRules = 20
export const MaxRuleLength = 200
export const MinWeight = 1
export const MaxWeight = 10
const defaultWeight = 5

export interface RulesDraft {
  version: number
  /** Like the wire rules, but a hard rule keeps the importance it had as a preference. */
  rules: AIRule[]
}

export function rulesDraft(rules: AIRules): RulesDraft {
  return {
    version: rules.version,
    rules: (rules.rules ?? []).map((rule) => ({ ...rule, weight: rule.weight || defaultWeight })),
  }
}

export function newRule(): AIRule {
  return { id: newClientCmdId(), text: '', hard: false, weight: defaultWeight }
}

/** One line of plain text: a line break typed or pasted into the field reads as a space. */
export function ruleText(rule: AIRule): string {
  return rule.text.replace(/\s+/g, ' ').trim()
}

/** What a save sends: a hard rule has no importance (`weight` 0). */
export function rulesToWrite(draft: RulesDraft): AIRule[] {
  return draft.rules.map((rule) => ({
    id: rule.id,
    text: ruleText(rule),
    hard: rule.hard,
    weight: rule.hard ? 0 : rule.weight,
  }))
}
