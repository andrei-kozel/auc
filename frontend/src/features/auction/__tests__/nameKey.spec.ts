import { existsSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { exactLotMatch, nameKey } from '../derive'
import { lot } from '../__fixtures__/builders'

/**
 * M3-04: the frontend `nameKey` and the Go `LotNameKey` must agree, or the "To {lot}" button and
 * the server's auto-add pick different lots (m3-design §2.1). Engineer A writes the shared
 * vectors; this reads the same file.
 */
const vectorsFile = resolve(process.cwd(), '../backend/internal/auction/testdata/namekey.json')

interface Vector {
  input: string
  key: string
}

function readVectors(): Vector[] {
  const raw = JSON.parse(readFileSync(vectorsFile, 'utf8')) as unknown
  // Either [{input, key}] or [[input, key]]: accept both shapes.
  const list = Array.isArray(raw)
    ? raw
    : ((raw as { cases?: unknown[]; vectors?: unknown[] }).cases ??
      (raw as { vectors?: unknown[] }).vectors ??
      [])
  return list.map((entry) =>
    Array.isArray(entry)
      ? { input: String(entry[0]), key: String(entry[1]) }
      : { input: String((entry as Vector).input), key: String((entry as Vector).key) },
  )
}

describe('nameKey parity with Go LotNameKey', () => {
  // Fails (not skips) without the file: the contract test must never pass silently (review L5).
  it('matches every vector of testdata/namekey.json', () => {
    expect(existsSync(vectorsFile)).toBe(true)
    const vectors = readVectors()
    expect(vectors.length).toBeGreaterThanOrEqual(20)
    const mismatches = vectors
      .filter(({ input, key }) => nameKey(input) !== key)
      .map(({ input, key }) => ({ input, want: key, got: nameKey(input) }))
    expect(mismatches).toEqual([])
  })

  it('follows Go semantics where JavaScript differs', () => {
    // Go unicode.IsSpace (incl. NEL, NBSP, ideographic space) plus U+FEFF, as LotNameKey trims.
    expect(nameKey('  Silksong ')).toBe('silksong')
    expect(nameKey('\t\nElden Ring\r\n')).toBe('elden ring')
    expect(nameKey('\u00a0Hades\u3000')).toBe('hades')
    expect(nameKey('\u0085Hades\u0085')).toBe('hades')
    expect(nameKey('\ufeffHades')).toBe('hades')
    // strings.ToLower: per character, no locale, no final-sigma rule.
    expect(nameKey('ПРИВЕТ Мир')).toBe('привет мир')
    expect(nameKey('İstanbul')).toBe('istanbul')
    expect(nameKey('ΟΔΟΣ')).toBe('οδοσ')
    expect(nameKey(undefined)).toBe('')
  })

  it('drives the exact lot match of the queue', () => {
    const lots = [lot('l1', 1, 'Silksong '), lot('l2', 2, 'silksong')]
    expect(exactLotMatch(lots, ' SILKSONG')?.id).toBe('l1')
  })
})
