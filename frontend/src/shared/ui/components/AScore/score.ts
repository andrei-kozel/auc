export interface ScoreThresholds {
  /** Lowest score that goes to review (design default 4). */
  review: number
  /** Lowest score that is auto-added (design default 7). */
  autoAdd: number
}

export type ScoreBand = 'reject' | 'review' | 'auto-add'

export const defaultThresholds: ScoreThresholds = { review: 4, autoAdd: 7 }

/** Bands from the AI rules editor: Reject 1–3 · Review 4–6 · Auto-add 7–10. */
export function scoreBand(score: number, t: ScoreThresholds = defaultThresholds): ScoreBand {
  if (score >= t.autoAdd) return 'auto-add'
  if (score >= t.review) return 'review'
  return 'reject'
}

export const bandTone = {
  reject: 'danger',
  review: 'warning',
  'auto-add': 'success',
} as const satisfies Record<ScoreBand, string>
