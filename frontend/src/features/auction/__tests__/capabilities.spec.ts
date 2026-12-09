import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import type { Viewer } from '@/shared/api/contract'
import type { PermissionName } from '@/shared/api/generated/commands'
import { can, canCommand, commandPermissions, type CommandOptions } from '../capabilities'

interface VectorEntry {
  type: string
  always: PermissionName[]
  withAmount?: PermissionName[]
  unlessAppend?: PermissionName[]
  withPaid?: PermissionName[]
  notes?: string
}

/** Written by the domain (`go test ./internal/auction -run TestPermissionVectors -update`). */
const vector = JSON.parse(
  readFileSync(
    resolve(process.cwd(), '../backend/internal/auction/testdata/permissions.json'),
    'utf8',
  ),
) as VectorEntry[]

const moderator = (permissions: PermissionName[]): Viewer => ({ role: 'moderator', permissions })

/** Every option combination of an entry with the permissions it then needs. */
function variants(entry: VectorEntry): { options: CommandOptions; required: PermissionName[] }[] {
  const out: { options: CommandOptions; required: PermissionName[] }[] = []
  for (const amount of [false, true])
    for (const paid of [false, true])
      for (const replaceMode of [undefined, 'replace', 'append']) {
        const required = new Set(entry.always)
        if (amount) for (const p of entry.withAmount ?? []) required.add(p)
        if (replaceMode !== 'append') for (const p of entry.unlessAppend ?? []) required.add(p)
        if (paid) for (const p of entry.withPaid ?? []) required.add(p)
        out.push({ options: { amount, paid, replaceMode }, required: [...required] })
      }
  return out
}

describe('capabilities (M4-03)', () => {
  it('the hand copy matches the domain vector entry by entry', () => {
    const fromVector = Object.fromEntries(
      vector.map(({ type, always, withAmount, unlessAppend, withPaid }) => {
        const rule: Record<string, PermissionName[]> = { always }
        if (withAmount) rule.withAmount = withAmount
        if (unlessAppend) rule.unlessAppend = unlessAppend
        if (withPaid) rule.withPaid = withPaid
        return [type, rule]
      }),
    )
    expect(commandPermissions).toEqual(fromVector)
  })

  it.each(vector.map((entry) => [entry.type, entry] as const))(
    '%s: allowed with exactly the required set, refused without any one of it',
    (type, entry) => {
      const wrong: string[] = []
      for (const { options, required } of variants(entry)) {
        const form = JSON.stringify(options)
        if (!canCommand(moderator(required), type, options)) wrong.push(`${form}: refused`)
        for (const missing of required) {
          const without = required.filter((p) => p !== missing)
          if (canCommand(moderator(without), type, options))
            wrong.push(`${form}: allowed without ${missing}`)
        }
      }
      expect(wrong).toEqual([])
    },
  )

  it('no viewer (Grants off) and the streamer may do everything', () => {
    const streamer: Viewer = { role: 'streamer', permissions: [] }
    for (const { type } of vector) {
      expect(canCommand(undefined, type, { amount: true, paid: true })).toBe(true)
      expect(canCommand(streamer, type, { amount: true, paid: true })).toBe(true)
    }
    expect(can(undefined, 'refunds')).toBe(true)
    expect(can(streamer, 'rollback')).toBe(true)
  })

  it('can() checks one permission of a moderator', () => {
    expect(can(moderator(['placeBids', 'refunds']), 'refunds')).toBe(true)
    expect(can(moderator(['placeBids']), 'refunds')).toBe(false)
    expect(can(moderator([]), 'viewAmounts')).toBe(false)
  })

  it('undo is decided per target by the server; an unknown command is refused to a moderator', () => {
    expect(canCommand(moderator([]), 'undo')).toBe(true)
    expect(canCommand(moderator(['placeBids', 'editLots']), 'lot.teleport')).toBe(false)
    expect(canCommand(undefined, 'lot.teleport')).toBe(true)
  })
})
