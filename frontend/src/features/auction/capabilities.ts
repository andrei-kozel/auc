/**
 * What the viewing user may do on the board (M4-03, m4-design §3.1, §8). The server decides
 * every command again; this only hides or disables controls. No viewer (Grants off, an older
 * server, no auction yet) or the `streamer` role means the streamer, who may do everything.
 */
import { RoleStreamer, type CommandType, type Viewer } from '@/shared/api/contract'
import type { PermissionName } from '@/shared/api/generated/commands'

/** The permissions one command needs, and those it needs only in some forms. */
export interface CommandRule {
  /** Always needed. */
  always: PermissionName[]
  /** Also needed when the command sets an amount (`lot.add` with a first bid). */
  withAmount?: PermissionName[]
  /** Also needed unless `lots.replace` appends (replacing deletes the lots there). */
  unlessAppend?: PermissionName[]
  /** Also needed when the command removes channel-point bids (`paidBids` given). */
  withPaid?: PermissionName[]
}

/**
 * Command → permissions. A hand copy of the domain's `auction.ClientCommandPermissions()`,
 * checked against `backend/internal/auction/testdata/permissions.json` entry by entry by
 * `__tests__/capabilities.spec.ts`. `undo` needs nothing here: the server checks each target
 * (its own events, or `undoOthers`).
 */
export const commandPermissions: Record<CommandType | 'rollback', CommandRule> = {
  'ai.choose': { always: ['reviewAI'] },
  'ai.override': { always: ['reviewAI'] },
  'ai.recheck': { always: ['reviewAI'] },
  'auction.end': { always: ['pickWinner'] },
  'auction.rename': { always: ['editSettings'] },
  'auction.setType': { always: ['editSettings'] },
  'bid.remove': { always: ['delete'], withPaid: ['refunds'] },
  'lot.add': { always: ['editLots'], withAmount: ['changeAmounts'] },
  'lot.addCost': { always: ['changeAmounts'] },
  'lot.delete': { always: ['delete'], withPaid: ['refunds'] },
  'lot.lock': { always: ['changeAmounts'] },
  'lot.merge': { always: ['groupLots'] },
  'lot.pin': { always: ['editLots'] },
  'lot.rename': { always: ['editLots'] },
  'lot.setAmount': { always: ['changeAmounts'] },
  'lots.clear': { always: ['delete'], withPaid: ['refunds'] },
  'lots.replace': {
    always: ['editLots', 'changeAmounts'],
    unlessAppend: ['delete'],
    withPaid: ['refunds'],
  },
  'queue.add': { always: ['changeAmounts'] },
  'queue.createLot': { always: ['placeBids'] },
  'queue.delete': { always: ['delete'], withPaid: ['refunds'] },
  'queue.place': { always: ['placeBids'] },
  'queue.split': { always: ['split', 'viewAmounts'] },
  rollback: { always: ['rollback', 'undoOthers'] },
  'timer.add': { always: ['timer'] },
  'timer.pause': { always: ['timer'] },
  'timer.reset': { always: ['timer'] },
  'timer.set': { always: ['timer'] },
  'timer.start': { always: ['timer'] },
  undo: { always: [] },
  'wheel.cancel': { always: ['pickWinner'] },
  'wheel.confirm': { always: ['pickWinner'] },
  'wheel.exclude': { always: ['pickWinner'] },
  'wheel.seal': { always: ['pickWinner'] },
  'wheel.spin': { always: ['pickWinner'] },
  'wheel.start': { always: ['pickWinner'] },
}

/** The form of a command, where its permissions depend on it. */
export interface CommandOptions {
  /** `lot.add` sets an amount (a first bid). */
  amount?: boolean
  /** The removal takes channel-point bids out (the paid-bids dialog will ask). */
  paid?: boolean
  /** `lots.replace` mode: `append` keeps the lots, anything else replaces them. */
  replaceMode?: string
}

/**
 * Is `viewer` the auction's streamer? Then no permission limits them, and the streamer-only
 * things of m4-design §3.3 (saves, a new auction) are theirs.
 */
export function isStreamer(viewer: Viewer | undefined): boolean {
  return !viewer || viewer.role === RoleStreamer
}

/** May `viewer` use permission `p`? No viewer = the streamer = yes. */
export function can(viewer: Viewer | undefined, p: PermissionName): boolean {
  if (isStreamer(viewer)) return true
  return viewer?.permissions?.includes(p) ?? false
}

/**
 * May `viewer` send command `type` in this form? A command the table does not know is refused to
 * a moderator (a newer server's command needs a newer table).
 */
export function canCommand(
  viewer: Viewer | undefined,
  type: string,
  options: CommandOptions = {},
): boolean {
  if (isStreamer(viewer)) return true
  const rule = (commandPermissions as Record<string, CommandRule | undefined>)[type]
  if (!rule) return false
  const has = (list: PermissionName[] | undefined) => (list ?? []).every((p) => can(viewer, p))
  if (!has(rule.always)) return false
  if (options.amount && !has(rule.withAmount)) return false
  if (options.replaceMode !== 'append' && !has(rule.unlessAppend)) return false
  if (options.paid && !has(rule.withPaid)) return false
  return true
}

/**
 * Does `viewer` receive per-bid amounts (m4-design §6.3)? Without `viewAmounts` the server sends
 * every bid without `amount`, `originalAmount` and `currency`; lot totals, effective and chances
 * still arrive. No viewer = the streamer = yes.
 */
export function seesBidAmounts(viewer: Viewer | undefined): boolean {
  return can(viewer, 'viewAmounts')
}

/**
 * Are per-bid amounts (a bid card, a lot's bid list, per-person sums, paid points) shown masked?
 * Yes when the streamer's Hide amounts is on (PD-15) or the viewer may not see them.
 */
export function bidAmountsHidden(viewer: Viewer | undefined, hideAmounts: boolean): boolean {
  return hideAmounts || !seesBidAmounts(viewer)
}
