import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { invitePresets, presetPermissions } from '../presets'

/** Written by the domain (`go test ./internal/auction -run TestPresetVectors -update`). */
const vectors = JSON.parse(
  readFileSync(resolve(process.cwd(), '../backend/internal/auction/testdata/presets.json'), 'utf8'),
) as Record<string, string[]>

describe('invite presets (M4-01)', () => {
  it('match the domain presets, in bit order', () => {
    expect(presetPermissions).toEqual(vectors)
  })

  it('lists exactly the presets the domain has', () => {
    expect([...invitePresets].sort()).toEqual(Object.keys(vectors).sort())
  })
})
