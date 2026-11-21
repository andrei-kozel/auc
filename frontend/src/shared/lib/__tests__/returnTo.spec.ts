import { describe, expect, it } from 'vitest'
import { afterAuthTarget, sanitizeReturnTo } from '../returnTo'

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

  it('allows at most 512 bytes of UTF-8, like the backend', () => {
    const ascii = `/${'a'.repeat(511)}`
    expect(sanitizeReturnTo(ascii)).toBe(ascii)
    expect(sanitizeReturnTo(`${ascii}a`)).toBe('/')

    const cyrillic = `/${'я'.repeat(255)}` // 1 + 255 · 2 = 511 bytes
    expect(sanitizeReturnTo(cyrillic)).toBe(cyrillic)
    const tooMany = `/${'я'.repeat(256)}` // 513 bytes, though only 257 UTF-16 units
    expect(tooMany.length).toBeLessThan(512)
    expect(sanitizeReturnTo(tooMany)).toBe('/')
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

describe('afterAuthTarget (L27)', () => {
  it.each([
    ['/login', '/'],
    ['/login/', '/'],
    ['/login#top', '/'],
    ['/login?x=1', '/'],
    ['/onboarding/handle', '/'],
    ['/onboarding/handle/', '/'],
    ['/login?returnTo=/settings', '/settings'],
    ['/onboarding/handle?returnTo=%2Fhistory', '/history'],
    ['/onboarding/handle?returnTo=/login', '/'],
    ['/settings#hotkeys', '/settings#hotkeys'],
    ['/loginx', '/loginx'],
    ['//evil.example', '/'],
  ])('%s → %s', (value, expected) => {
    expect(afterAuthTarget(value)).toBe(expected)
  })
})
