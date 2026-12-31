import { isApiError } from '@/shared/api/http'
import { isUnreachable } from './commands'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import {
  CodeForbidden,
  CodeNotFound,
  CodeConflict,
  CodeQueueNotEmpty,
  CodeRolledBack,
  CodeTooManyDependents,
} from '@/shared/api/generated/dto'
import {
  CodeBusy,
  CodeDependents,
  CodeEnded,
  CodeInvalid,
  CodeHandleRequired,
  CodeLimit,
  CodeNotInvertible,
  CodeGameRunning,
  CodeSealRequired,
  CodeSpinInProgress,
  CodeSpinStale,
  CodeTimerRunning,
  CodeWheelEmpty,
  MaxNamedSaves,
  CodeNotConnected,
  CodeNotEnded,
  CodePaidChoiceRequired,
  CodeUnsettledRedemptions,
  type Limits,
} from '@/shared/api/contract'

type Translate = (key: string, named?: Record<string, unknown>) => string

/** A user-facing message for a failed command or save (M1 design §4.9; M1-12 limits). */
export function commandErrorMessage(
  error: unknown,
  t: Translate,
  limits?: Limits,
  num: (value: number) => string = String,
): string {
  if (!isApiError(error)) return t('errors.unknown')
  if (error.status === 401) return t('commandErrors.sessionEnded')
  if (isUnreachable(error)) return t('commandErrors.unreachable')
  if (error.status === 413) return t('errors.tooLarge')
  switch (error.code) {
    case CodeInvalid:
    case 'unknown_command':
    case 'bad_request':
      return t('commandErrors.invalid')
    case CodeNotFound:
      return t('commandErrors.notFound')
    case CodeConflict:
      return t('commandErrors.conflict')
    case CodeLimit:
      if (error.limit === 'bids')
        return t('commandErrors.limitBids', { max: num(limits?.maxBids ?? 10000) })
      if (error.limit === 'lots')
        return t('commandErrors.limitLots', { max: num(limits?.maxLots ?? 2000) })
      if (error.limit === 'saves') return t('commandErrors.limitSaves', { max: num(MaxNamedSaves) })
      return t('commandErrors.limit')
    case CodeEnded:
      return t('commandErrors.ended')
    case CodeForbidden:
      return t('commandErrors.forbidden')
    case CodeNotInvertible:
      return t('commandErrors.notInvertible')
    case CodeDependents:
      return t('commandErrors.dependents')
    case CodeRolledBack:
      return t('commandErrors.rolledBack')
    case CodeTooManyDependents:
      return t('commandErrors.tooManyDependents')
    case CodeBusy:
      return t('commandErrors.busy')
    case CodeHandleRequired:
      return t('commandErrors.handleRequired')
    case 'no_auction':
      return t('commandErrors.noAuction')
    case CodeWheelEmpty:
      return t('commandErrors.wheelEmpty')
    case CodeSpinInProgress:
      return t('commandErrors.spinInProgress')
    case CodeGameRunning:
      return t('commandErrors.gameRunning')
    case CodeSealRequired:
      return t('commandErrors.sealRequired')
    case CodeSpinStale:
      return t('commandErrors.spinStale')
    case CodeTimerRunning:
      return t('commandErrors.timerRunning')
    case CodeQueueNotEmpty:
      return t('commandErrors.queueNotEmpty')
    case CodeNotConnected:
      return t('commandErrors.notConnected')
    case CodeUnsettledRedemptions:
      return t('commandErrors.unsettledRedemptions')
    case CodeNotEnded:
      return t('commandErrors.notEnded')
    case CodePaidChoiceRequired:
      return t('commandErrors.paidChoiceRequired')
    default:
      return apiErrorMessage(error, t)
  }
}

/**
 * A failed save write: a table over the lot or bid limit cannot be stored (the server answers
 * 409 limit with "lots" or "bids"); anything else as for commands.
 */
export function saveErrorMessage(
  error: unknown,
  t: Translate,
  limits?: Limits,
  num: (value: number) => string = String,
): string {
  if (isApiError(error, CodeLimit) && error.limit === 'bids')
    return t('saves.overBids', { max: num(limits?.maxBids ?? 10000) })
  if (isApiError(error, CodeLimit) && error.limit === 'lots')
    return t('saves.overLots', { max: num(limits?.maxLots ?? 2000) })
  return commandErrorMessage(error, t, limits, num)
}
