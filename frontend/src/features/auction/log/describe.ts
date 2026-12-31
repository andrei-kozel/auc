/**
 * Log entries as text (M4-04). The server describes each event as `changes` (m4-design §4.2);
 * this turns them into sentences with names from the log's `people` and `lots`. Pure: the
 * translator and the formatters come in, so it is unit-tested without a component.
 */
import type {
  Change,
  ChangeBid,
  ChangeCheck,
  ChangeLot,
  ChangeTimer,
  ChangeWinner,
} from '@/shared/api/generated/commands'
import type { EventActor, LogEntry, LogLot } from '@/shared/api/generated/dto'
import { formatDuration } from '@/shared/ui'

export interface DescribeContext {
  /** With `plural`, the message's plural form for that count. */
  t: (key: string, values?: Record<string, unknown>, plural?: number) => string
  num: (n: number) => string
  /** A percentage (0..100) without its sign (formatPercent). */
  pct: (percent: number) => string
  /** User ids and participant ids → names. */
  people: Record<string, string>
  lots: Record<string, LogLot>
  /** Per-bid amounts hidden (Hide amounts, or no View amounts). */
  amountsHidden: boolean
  /** Streamer's Hide amounts display toggle (also hides locked winning chances). */
  displayHidden?: boolean
  /** Is the wheel of the spin at `seq` still turning? Then its result is not told yet. */
  turning?: (seq: number) => boolean
}

/** Changes that name the result of a spin. */
const spinResults = new Set(['wheel.outcome', 'wheel.knockedOut', 'wheel.duel'])

/** Who did it: a person's name, "Twitch" for the integration, "AI" for AI checks, "System" otherwise. */
export function actorName(actor: EventActor, ctx: DescribeContext): string {
  if (actor.kind === 'integration') return ctx.t('log.twitch')
  if (actor.kind === 'ai') return ctx.t('log.ai')
  if (actor.kind === 'system' || !actor.id) return ctx.t('log.system')
  return ctx.people[actor.id] ?? ctx.t('log.deletedUser')
}

function lotLabel(id: string | null | undefined, ctx: DescribeContext): string {
  if (!id) return ctx.t('log.queue')
  const lot = ctx.lots[id]
  return lot ? ctx.t('log.lot', { number: lot.number, name: lot.name }) : ctx.t('log.unknownLot')
}

function personName(id: string | undefined, ctx: DescribeContext): string {
  return (id && ctx.people[id]) || ctx.t('log.someone')
}

/** A message with a count: its plural form, the count formatted. */
function count(key: string, n: number, ctx: DescribeContext, values: Record<string, unknown> = {}) {
  return ctx.t(key, { ...values, n: ctx.num(n) }, n)
}

function timerText(v: ChangeTimer, ctx: DescribeContext): string {
  return ctx.t(`log.timerState.${v.state}`, { time: formatDuration(v.remainingMs / 1000) })
}

/** The amount change of bid `id` that follows index i, if shown. */
function amountOf(changes: Change[], i: number, id: string | undefined, ctx: DescribeContext) {
  const next = changes[i + 1]
  if (!next || next.entity !== 'bid' || next.field !== 'amount' || next.id !== id) return undefined
  if (ctx.amountsHidden) return null // consumed, not shown
  const v = (next.to ?? next.from) as number
  return ctx.num(v)
}

/** The AI check of a bid after a change: its result, a person's score, or none. */
function checkText(check: ChangeCheck | null | undefined, ctx: DescribeContext): string {
  const { t } = ctx
  if (!check) return t('log.check.none')
  if (check.state === 'checking')
    return check.title ? t('log.check.startedFor', { title: check.title }) : t('log.check.started')
  if (check.state === 'unavailable') return t('log.check.unavailable')
  const title = check.title ?? ''
  if (check.score) {
    const key = check.person ? 'log.check.personScore' : 'log.check.score'
    return t(key, { title, score: ctx.num(check.score) })
  }
  return title ? t('log.check.found', { title }) : t('log.check.unsure')
}

/** The lines of one entry, in change order. */
export function describeEntry(entry: LogEntry, ctx: DescribeContext): string[] {
  const { t } = ctx
  const lines: string[] = []
  const ch = entry.changes
  for (let i = 0; i < ch.length; i++) {
    const c = ch[i]!
    const key = `${c.entity}.${c.field}`
    if (spinResults.has(key) && ctx.turning?.(entry.seq)) {
      lines.push(t('log.turning'))
      continue
    }
    switch (key) {
      case 'auction.name':
        lines.push(
          c.from === undefined
            ? t('log.auctionCreated', { name: c.to })
            : t('log.auctionName', { from: c.from, to: c.to }),
        )
        break
      case 'auction.type':
        if (c.from !== undefined) lines.push(t('log.auctionType'))
        break
      case 'auction.state':
        lines.push(t('log.auctionEnded'))
        break
      case 'auction.winner': {
        const w = c.to as ChangeWinner
        const lot = lotLabel(w.lot, ctx)
        if (!w.lot) lines.push(t('log.noWinner'))
        else if (w.method === 'dropout' || w.method === 'battle')
          lines.push(t('log.winnerHow', { lot, how: t(`ended.how.${w.method}`) }))
        else lines.push(t('log.winner', { lot }))
        break
      }
      case 'auction.replace':
        lines.push(t(`log.replace.${String(c.to)}`))
        break
      case 'lot.added':
      case 'lot.removed': {
        const v = (c.to ?? c.from) as ChangeLot
        const lot = t('log.lot', { number: v.number, name: v.name })
        lines.push(t(c.field === 'added' ? 'log.lotAdded' : 'log.lotRemoved', { lot }))
        break
      }
      case 'lot.name':
        lines.push(t('log.lotName', { from: c.from, to: c.to }))
        break
      case 'lot.pinned':
        lines.push(t(c.to ? 'log.pinned' : 'log.unpinned', { lot: lotLabel(c.id, ctx) }))
        break
      case 'lot.lock':
        lines.push(
          c.to === null || c.to === undefined
            ? t('log.unlocked', { lot: lotLabel(c.id, ctx) })
            : ctx.displayHidden
              ? t('log.lockedHidden', { lot: lotLabel(c.id, ctx) })
              : t('log.locked', {
                  lot: lotLabel(c.id, ctx),
                  pct: ctx.pct((c.to as number) / 100),
                }),
        )
        break
      case 'lot.merged':
        lines.push(
          count('log.merged', (c.from as string[]).length, ctx, { lot: lotLabel(c.id, ctx) }),
        )
        break
      case 'lot.unmerged':
        lines.push(
          count('log.unmerged', (c.to as string[]).length, ctx, { lot: lotLabel(c.id, ctx) }),
        )
        break
      case 'bid.added':
      case 'bid.removed': {
        const v = (c.to ?? c.from) as ChangeBid
        const amount = amountOf(ch, i, c.id, ctx)
        if (amount !== undefined) i++
        const values = {
          who: personName(v.participant, ctx),
          place: lotLabel(v.lot, ctx),
          amount: amount ?? '',
        }
        const base = c.field === 'added' ? 'log.bidAdded' : 'log.bidRemoved'
        lines.push(t(amount ? base : `${base}Hidden`, values))
        break
      }
      case 'bid.amount': // an amount without its bid line (cut by the bound)
        break
      case 'bid.place':
        lines.push(
          t('log.bidMoved', {
            from: lotLabel(c.from as string | null, ctx),
            to: lotLabel(c.to as string | null, ctx),
          }),
        )
        break
      case 'bid.returned':
        lines.push(count('log.returned', c.to as number, ctx))
        break
      case 'bid.dropped':
        lines.push(count('log.dropped', c.to as number, ctx))
        break
      case 'bid.outcome':
        lines.push(t(`log.paid.${String(c.to)}`))
        break
      case 'bid.check':
        lines.push(checkText(c.to as ChangeCheck | null | undefined, ctx))
        break
      case 'bid.autoRefund':
        lines.push(t('log.autoRefund'))
        break
      case 'timer.reason':
        lines.push(t(`log.timerReason.${String(c.to)}`))
        break
      case 'timer.state':
        lines.push(
          t('log.timerChange', {
            from: timerText(c.from as ChangeTimer, ctx),
            to: timerText(c.to as ChangeTimer, ctx),
          }),
        )
        break
      case 'wheel.outcome':
        lines.push(t('log.spun', { lot: lotLabel(c.to as string, ctx) }))
        break
      case 'wheel.knockedOut':
        lines.push(t('log.knockedOut', { lot: lotLabel(c.to as string, ctx) }))
        break
      case 'wheel.duel':
        lines.push(t('log.duel', { lot: lotLabel(c.to as string, ctx) }))
        break
      case 'wheel.game': // started: to the format; given up: from it
        lines.push(
          c.to
            ? t('log.gameStarted', { format: t(`log.format.${String(c.to)}`) })
            : t('log.gameGivenUp', { format: t(`log.format.${String(c.from)}`) }),
        )
        break
      case 'wheel.onWheel':
        lines.push(t(c.to ? 'log.onWheel' : 'log.offWheel', { lot: lotLabel(c.id, ctx) }))
        break
      case 'wheel.seal':
        lines.push(t('log.sealed'))
        break
      case 'event.undone':
        lines.push(count('log.undone', (c.to as number[]).length, ctx))
        break
      case 'event.rolledBack': // RolledBack: to the seq; RollbackReverted: from it
        lines.push(
          c.to !== undefined && c.to !== null
            ? t('log.rolledBack', { seq: c.to })
            : t('log.rollbackUndone', { seq: c.from }),
        )
        break
      case 'bid.requeued':
        lines.push(count('log.requeued', c.to as number, ctx))
        break
      case 'bid.keptRemoved':
        lines.push(count('log.keptRemoved', c.to as number, ctx))
        break
      case 'event.more':
        lines.push(count('log.more', c.to as number, ctx))
        break
      default:
        lines.push(t('log.unknown', { type: entry.type }))
    }
  }
  return lines
}

/** Consecutive entries of one command (same `cmdSeq`), newest first like the log. */
export interface LogGroup {
  cmdSeq: number
  entries: LogEntry[]
}

export function groupEntries(items: LogEntry[]): LogGroup[] {
  const out: LogGroup[] = []
  for (const it of items) {
    const last = out[out.length - 1]
    if (last && last.cmdSeq === it.cmdSeq) last.entries.push(it)
    else out.push({ cmdSeq: it.cmdSeq, entries: [it] })
  }
  return out
}
