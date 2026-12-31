import { describe, expect, it } from 'vitest'
import { ApiError } from '@/shared/api/http'
import { createAppI18n } from '@/shared/i18n'
import { CodeGameRunning, CodeRolledBack, CodeTooManyDependents } from '@/shared/api/generated/dto'
import { commandErrorMessage } from '../commandErrors'

describe('commandErrorMessage (M4 undo refusals)', () => {
  it.each(['en', 'ru'] as const)('names rolled_back and too_many_dependents (%s)', (locale) => {
    const i18n = createAppI18n(locale)
    const t = (key: string, named?: Record<string, unknown>) => i18n.global.t(key, named ?? {})
    const rolledBack = commandErrorMessage(new ApiError(409, CodeRolledBack, 'x'), t)
    const tooMany = commandErrorMessage(new ApiError(409, CodeTooManyDependents, 'x'), t)
    expect(rolledBack).toBe(t('commandErrors.rolledBack'))
    expect(tooMany).toBe(t('commandErrors.tooManyDependents'))
    expect(rolledBack).not.toBe('commandErrors.rolledBack')
    expect(tooMany).not.toBe('commandErrors.tooManyDependents')
    expect(rolledBack).not.toBe(tooMany)
  })
})

describe('commandErrorMessage (M7)', () => {
  it('says what to do when a wheel game keeps the timer from starting', () => {
    const text = (locale: 'en' | 'ru') => {
      const t = (key: string, named?: Record<string, unknown>) =>
        createAppI18n(locale).global.t(key, named ?? {})
      return commandErrorMessage(new ApiError(409, CodeGameRunning, 'x'), t)
    }
    expect(text('en')).toBe('Finish the wheel game or give it up first.')
    expect(text('ru')).toBe('Сначала доиграйте игру на колесе или прервите её.')
  })
})
