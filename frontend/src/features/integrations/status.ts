import type { Integration } from '@/shared/api/contract'

type Translate = (key: string, named?: Record<string, unknown>) => string

/** The AStatusPill look of a connection status (m3-design §5.3 "UI says"). */
export type PillStatus = 'active' | 'reconnecting' | 'error' | 'idle' | 'info'

const knownStatuses = ['active', 'paused', 'reconnecting', 'error', 'needs_reauth'] as const
type KnownStatus = (typeof knownStatuses)[number]

/** The connection's status, `notConnected` when there is none; unknown values read as `error`. */
export function statusOf(integration: Integration | undefined): KnownStatus | 'notConnected' {
  if (!integration?.connected) return 'notConnected'
  const status = integration.status ?? 'reconnecting'
  return (knownStatuses as readonly string[]).includes(status) ? (status as KnownStatus) : 'error'
}

export function pillOf(integration: Integration | undefined): PillStatus {
  switch (statusOf(integration)) {
    case 'active':
      return 'active'
    case 'paused':
      return 'info'
    case 'reconnecting':
      return 'reconnecting'
    case 'notConnected':
      return 'idle'
    default:
      return 'error'
  }
}

export function statusText(integration: Integration | undefined, t: Translate): string {
  return t(`integrations.status.${statusOf(integration)}`)
}

const knownErrors = new Set([
  'cancelled',
  'wrong_account',
  'missing_scopes',
  'not_affiliate',
  'expired',
  'failed',
  'unavailable',
  'handle_required',
  'rate_limited',
  'not_configured',
  'token_revoked',
  'subscription_failed',
  'callback_unreachable',
  'twitch_unavailable',
  'title_too_long',
  'title_taken',
  'rewards_limit',
  'cost_invalid',
  'not_manageable',
  'deleted_on_twitch',
  'rejected_by_twitch',
])

/** Plain language for a connection, callback or reward error code (never Twitch's own text). */
export function twitchErrorText(code: string | undefined, t: Translate): string {
  const key = code && knownErrors.has(code) ? code : 'unknown'
  return t(`twitchErrors.${key}`, { app: t('app.name') })
}
