/**
 * Undo from the log (M4-05, m4-design §4.3, PD-24): which events "undo this action" sends, and
 * whether the viewer may try. Pure, so it is unit-tested without a component. The server
 * decides every undo again.
 */
import type { EventActor, LogEntry, Viewer } from '@/shared/api/generated/dto'
import { can, isStreamer } from '../capabilities'

/** A timer extension a bid caused (`TimerChanged{reason:"extend"}`): never undone with the bid. */
export function isAutoExtend(entry: LogEntry): boolean {
  return (
    entry.type === 'TimerChanged' &&
    entry.changes.some((c) => c.entity === 'timer' && c.field === 'reason' && c.to === 'extend')
  )
}

/**
 * The seqs "undo this action" sends for the entries of one command group, oldest first: the
 * frontend mirror of the domain's `auction.CommandTargets` (every event of the command except
 * an auto-extension and events that cannot be undone, such as a paid bid's arrival next to its
 * auto-placement), less what is already undone or rolled back. Empty: nothing to offer.
 */
export function undoTargets(entries: readonly LogEntry[]): number[] {
  return entries
    .filter((e) => e.undoable && !e.undoneBy && !e.rolledBackBy && !isAutoExtend(e))
    .map((e) => e.seq)
    .sort((a, b) => a - b)
}

/**
 * May the viewer try to undo an action by `actor`? Their own needs only the original command's
 * permission, which the server checks; someone else's (another person, Twitch, the system) also
 * needs Undo others. No viewer or the streamer: yes.
 */
export function mayUndo(
  actor: EventActor,
  viewer: Viewer | undefined,
  userId: string | undefined,
): boolean {
  if (isStreamer(viewer)) return true
  const own = actor.kind === 'moderator' && !!userId && actor.id === userId
  return own || can(viewer, 'undoOthers')
}

/** `a` and `b` together, each seq once, oldest first. */
export function unionSeqs(a: readonly number[], b: readonly number[]): number[] {
  return [...new Set([...a, ...b])].sort((x, y) => x - y)
}
