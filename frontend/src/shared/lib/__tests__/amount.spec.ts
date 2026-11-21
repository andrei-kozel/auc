import { describe, expect, it } from 'vitest'
import { parseAmount, parseDuration } from '../amount'

describe('parseAmount', () => {
  it.each([
    ['1500', 1500],
    [' 1 500 ', 1500],
    ['1 500', 1500],
    ['1,500', 1500],
    ['1.500.000', 1500000],
    ["1'500", 1500],
    ['+300', 300],
    ['-200', -200],
    ['−200', -200],
    ['0', 0],
  ])('%s → %d', (text, expected) => {
    expect(parseAmount(text)).toBe(expected)
  })

  it.each(['', 'abc', '1.5', '12,34', '1,5000', '10e3', '--1', '99999999999999999999'])(
    'rejects %s',
    (text) => {
      expect(parseAmount(text)).toBeUndefined()
    },
  )
})

describe('parseDuration', () => {
  it.each([
    ['1:30', 90_000],
    ['0:05', 5_000],
    ['12:00', 720_000],
    ['1:02:03', 3_723_000],
    ['5', 300_000],
  ])('%s → %d ms', (text, expected) => {
    expect(parseDuration(text)).toBe(expected)
  })

  it.each(['', '1:60', 'a:bc', '1:2:3:4', '1.5'])('rejects %s', (text) => {
    expect(parseDuration(text)).toBeUndefined()
  })
})
