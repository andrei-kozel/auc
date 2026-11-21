import { describe, expect, it } from 'vitest'
import { sanitizeReturnTo } from '../returnTo'

describe('sanitizeReturnTo', () => {
  it.each(['/', '/settings', '/onboarding/handle?returnTo=%2Fx', '/a/b?c=d#e', '/@streamer/live'])(
    'keeps the in-app path %s',
    (path) => {
      expect(sanitizeReturnTo(path)).toBe(path)
    },
  )

  it.each([
    ['protocol-relative', '//evil.example'],
    ['absolute URL', 'https://evil.example/'],
    ['javascript URL', 'javascript:alert(1)'],
    ['relative without slash', 'settings'],
    ['backslash after slash', '/\\evil.example'],
    ['tab inside the slashes', '/\t/evil.example'],
    ['newline', '/a\nb'],
    ['space', '/a b'],
    ['empty', ''],
    ['too long', `/${'a'.repeat(3000)}`],
  ])('rejects %s', (_name, value) => {
    expect(sanitizeReturnTo(value)).toBe('/')
  })

  it('rejects non-strings and uses the first value of a query array', () => {
    expect(sanitizeReturnTo(undefined)).toBe('/')
    expect(sanitizeReturnTo(null)).toBe('/')
    expect(sanitizeReturnTo(42)).toBe('/')
    expect(sanitizeReturnTo(['/first', '/second'])).toBe('/first')
    expect(sanitizeReturnTo(['//evil.example', '/ok'])).toBe('/')
  })

  it('uses the given fallback', () => {
    expect(sanitizeReturnTo('//x', '/home')).toBe('/home')
  })
})
