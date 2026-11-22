import { describe, expect, it } from 'vitest'
import { createAppI18n } from '@/shared/i18n'
import type { Redemption } from '@/shared/api/contract'
import { twitchErrorText } from '../status'
import { twitchText } from '@/features/redemptions/wording'

/** Codes the backend sends (D: connect callback and connection status; B: redemption rows). */
const callbackCodes = [
  'cancelled',
  'expired',
  'failed',
  'unavailable',
  'wrong_account',
  'missing_scopes',
  'not_affiliate',
  'handle_required',
  'rate_limited',
  'not_configured',
]
const connectionCodes = [
  'token_revoked',
  'missing_scopes',
  'subscription_failed',
  'callback_unreachable',
  'twitch_unavailable',
]
const statusErrors = [
  'settled_on_twitch',
  'reward_deleted',
  'not_manageable',
  'needs_reauth',
  'rejected_by_twitch',
  'still_counted',
  'unchanged_on_twitch',
  'not_found_on_twitch',
]

describe.each(['en', 'ru'] as const)('error codes have their own plain text (%s)', (locale) => {
  const i18n = createAppI18n(locale)
  const t = (key: string, named?: Record<string, unknown>) => i18n.global.t(key, named ?? {})
  const generic = twitchErrorText('no_such_code', t)

  it.each([...callbackCodes, ...connectionCodes])('twitch error %s', (code) => {
    const text = twitchErrorText(code, t)
    expect(text).not.toBe(generic)
    // A raw code (with its underscore) never reaches the user; plain words like "cancelled" may.
    expect(text).not.toMatch(/[a-z]+_[a-z_]+/)
  })

  it('not_affiliate explains Affiliate or Partner', () => {
    expect(twitchErrorText('not_affiliate', t)).toMatch(
      locale === 'en' ? /Affiliate or Partner/ : /компаньонам и партнёрам/,
    )
  })

  it.each(statusErrors)('redemption statusError %s', (statusError) => {
    const row = { status: 'unfulfilled', statusError } as Redemption
    const unknown = twitchText({ ...row, statusError: 'no_such_code' }, t).error
    const text = twitchText(row, t).error
    expect(text).toBeTruthy()
    expect(text).not.toBe(unknown)
    expect(text).not.toContain(statusError)
  })
})
