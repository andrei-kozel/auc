/**
 * The permission sets behind the three invite presets (M4-01, m4-design §3.2), in the domain's
 * bit order. A copy of `auction.Presets`, checked against `testdata/presets.json` by
 * `__tests__/presets.spec.ts`; the invite page and Settings show these without asking the server.
 */
import type { PermissionName } from '@/shared/api/generated/commands'

export const invitePresets = ['helper', 'moderator', 'cohost'] as const
export type InvitePreset = (typeof invitePresets)[number]

export const presetPermissions: Record<InvitePreset, PermissionName[]> = {
  helper: ['placeBids', 'editLots', 'viewAmounts', 'groupLots'],
  moderator: [
    'placeBids',
    'editLots',
    'split',
    'delete',
    'reviewAI',
    'timer',
    'viewAmounts',
    'undoOthers',
    'groupLots',
  ],
  cohost: [
    'placeBids',
    'editLots',
    'split',
    'delete',
    'changeAmounts',
    'reviewAI',
    'timer',
    'pickWinner',
    'refunds',
    'viewAmounts',
    'undoOthers',
    'groupLots',
    'rollback',
  ],
}
