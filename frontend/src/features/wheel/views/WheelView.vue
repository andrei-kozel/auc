<script setup lang="ts">
import SettingsFailedNotice from '@/features/settings/components/SettingsFailedNotice.vue'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import {
  ABanner,
  AButton,
  AIcon,
  ASegmented,
  ASkeleton,
  useReducedMotion,
  useToast,
  type IconName,
  type MenuItem,
} from '@/shared/ui'
import { getRealtimeClient } from '@/shared/api/ws'
import type {
  GameFormat,
  OwnGameStart,
  OwnSpinResult,
  Seal,
  Spin,
  WheelSlot,
} from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import AppShell from '@/features/shell/AppShell.vue'
import ConnectionBanner from '@/features/auction/components/ConnectionBanner.vue'
import { useAuctionStore } from '@/features/auction/store'
import { useCommand } from '@/features/auction/useCommand'
import { commandErrorMessage } from '@/features/auction/commandErrors'
import { useSettingsStore } from '@/features/settings/store'
import { useSettleStore } from '@/features/redemptions/settle'
import { OwnWheelSaveError, useOwnWheelStore } from '../store'
import { isApiError } from '@/shared/api/http'
import { CodeConflict } from '@/shared/api/generated/dto'
import { CodeSpinInProgress, CodeSpinStale } from '@/shared/api/contract'
import { gameModel, itemsModel, lotsModel, spinModel, type WheelModel } from '../model'
import { atOrBelowAtStart, isOver, isRoundOf, nextWheel, roundResult, weightAtStart } from '../game'
import { pickedByWheel } from '@/shared/lib/winnerMethod'
import { useClockKnown } from '../useClockKnown'
import { useWheelCommand, type Refused } from '../useWheelCommand'
import { useWheelGame } from '../useWheelGame'
import { useStageTop } from '../useStageTop'
import { useWheelLayout } from '../useWheelLayout'
import { wheelOptionsOf } from '../wheelOptions'
import { useSpinPlayback, type PlaybackFrame } from '../useSpinPlayback'
import WheelCanvas from '../components/WheelCanvas.vue'
import WheelPointer from '../components/WheelPointer.vue'
import WheelEffects from '../components/WheelEffects.vue'
import WheelSlotList from '../components/WheelSlotList.vue'
import SpinButton, { type WayOut } from '../components/SpinButton.vue'
import WheelLine from '../components/WheelLine.vue'
import WheelTopRow from '../components/WheelTopRow.vue'
import WheelBar from '../components/WheelBar.vue'
import type { WheelWinner } from '../components/WheelResult.vue'
import WinnerReveal from '../components/WinnerReveal.vue'
import ConfirmWinnerDialog from '../components/ConfirmWinnerDialog.vue'
import SpinSettingsDialog from '../components/SpinSettingsDialog.vue'
import CenterImage from '../components/CenterImage.vue'
import OwnListEditor from '../components/OwnListEditor.vue'
import GamePanel from '../components/GamePanel.vue'
import GameNotes from '../components/GameNotes.vue'
import GiveUpDialog from '../components/GiveUpDialog.vue'
import OffWheelList from '../components/OffWheelList.vue'
import SealPanel from '../components/SealPanel.vue'

/**
 * /wheel (M2-01…M2-05, design "3 · Wheel"). Two sources: the live auction's lots (spins are
 * auction events; the winner can be confirmed, which ends the auction) and the streamer's own
 * list (spins never touch an auction). The server draws every spin; this page only plays it on
 * the server clock. Spin settings open as a dialog.
 *
 * Two arrangements of the same wheel (`useWheelLayout`), and in both the format is chosen in the
 * spin settings only. Wide (DT-02): one screen, with a header and its toolbar, the lists beside the
 * wheel and as high as it, and in the free corners beside the wheel what belongs to a game, the
 * last result and the fairness line; the result opens as a dialog. On phones and narrow windows
 * (`compact`, WH-01): one row on top, one line above the wheel, the whole wheel, and a bar at the
 * bottom in which the result comes up; the lists are under the wheel. Nothing above the wheel and
 * nothing in the resting height of the bar depends on the state, so the wheel never moves.
 *
 * Wheel games (M7-01, M7-02) are played on either wheel, one spin per round: while a round turns
 * everything here shows the game as it was before it (`useWheelGame`), and the result dialog
 * opens after the last round only. Verifiable random (M7-03) adds the ticket and its fingerprint
 * to the auction wheel.
 */
type Source = 'auction' | 'own'

const { t } = useI18n()
const fmt = useFormat()
const toast = useToast()
const route = useRoute()
const router = useRouter()
const auction = useAuctionStore()
const own = useOwnWheelStore()
const settingsStore = useSettingsStore()
const pauseCommand = useCommand()
const reduced = useReducedMotion()
const layout = useWheelLayout()
const compact = computed(() => layout.value !== 'wide')

/** QA overlay (?wheelDebug=1): dev builds, or builds made with VITE_WHEEL_DEBUG=1. */
const debugAllowed = import.meta.env.DEV || import.meta.env.VITE_WHEEL_DEBUG === '1'
const debug = computed(() => debugAllowed && route.query.wheelDebug === '1')
const hasAuction = computed(() => auction.phase === 'live' || auction.phase === 'ended')
const source = computed<Source>(() => {
  const wanted = route.query.source
  if (wanted === 'own') return 'own'
  if (wanted === 'auction') return 'auction'
  return hasAuction.value || auction.phase === 'loading' || auction.phase === 'idle'
    ? 'auction'
    : 'own'
})
/**
 * The auction is still being looked up and the URL does not ask for the own list: show a
 * neutral loading state, not the own list (QA BUG-02).
 */
const deciding = computed(
  () => route.query.source !== 'own' && (auction.phase === 'idle' || auction.phase === 'loading'),
)
const sourceModel = computed<Source>({
  get: () =>
    source.value === 'auction' && !hasAuction.value && !deciding.value ? 'own' : source.value,
  set: (value) => {
    // The debug flag is not carried along: it is for the page it was typed on.
    const { wheelDebug: _debug, ...query } = route.query
    void _debug
    void router.replace({ query: { ...query, source: value } })
  },
})
const sourceOptions = computed(() => [
  { value: 'auction' as const, label: t('wheel.sourceAuction'), disabled: !hasAuction.value },
  { value: 'own' as const, label: t('wheel.sourceOwn') },
])
const isAuction = computed(() => sourceModel.value === 'auction')

const wheelSettings = computed(() => settingsStore.settings.wheel)
// One rule for both wheels: chances reveal the standings (the own list may hold a blind
// auction's copied totals).
const hideAmounts = computed(() => settingsStore.effectiveHideAmounts)

// ── the spin being played ──
const clockKnown = useClockKnown()
/** The own list's spin as it was loaded with the page, before the server clock was known. */
let loadedSpin: string | undefined
const activeSpin = computed<Spin | null>(() => {
  if (isAuction.value) return auction.spin
  return !clockKnown.value && own.spin?.id === loadedSpin ? null : own.spin
})

const canvas = ref<InstanceType<typeof WheelCanvas>>()
const pointer = ref<InstanceType<typeof WheelPointer>>()
const effects = ref<InstanceType<typeof WheelEffects>>()
const line = ref<InstanceType<typeof WheelLine>>()
const bar = ref<InstanceType<typeof WheelBar>>()
const hub = ref<HTMLButtonElement>()
const debugEl = ref<HTMLElement>()
const announcement = ref('')
let lastRotation = 0

let lastDebug = ''

function onFrame(frame: PlaybackFrame) {
  lastRotation = frame.rotation
  canvas.value?.setRotation(frame.rotation)
  pointer.value?.follow(frame.rotation)
  line.value?.follow(frame.rotation)
  lastDebug = `p ${frame.p.toFixed(4)}  rotation ${frame.rotation.toFixed(3)}°  serverNow−startAt ${Math.round(frame.elapsedMs)} ms`
  const el = debugEl.value
  if (el) el.textContent = lastDebug
}
// The overlay may appear after the last frame (a finished spin loaded while deciding): show it.
watch(debugEl, (el) => {
  if (el) el.textContent = lastDebug
})

/**
 * The winner gets a moment on the wheel before the result dialog covers it: the other slices
 * dim, the winner flashes, a ring and confetti burst from the hub. Without motion the dialog
 * opens at once.
 */
const RevealDelayMs = 900
/** Between the stop and the result dialog. */
const celebrating = ref(false)
let revealTimer: ReturnType<typeof setTimeout> | undefined
/** A round that just stopped: its wheel stays for a moment before the slices leave. */
const holding = ref<string>()

function stopCelebrating() {
  clearTimeout(revealTimer)
  revealTimer = undefined
  celebrating.value = false
  holding.value = undefined
}

function celebrate() {
  canvas.value?.celebrate()
  effects.value?.celebrate()
  pointer.value?.dip()
  const el = hub.value
  if (el && typeof el.animate === 'function')
    el.animate([{ scale: 1.18 }, { scale: 1 }], {
      duration: 420,
      easing: 'cubic-bezier(0.2, 0, 0, 1)',
    })
}

async function showResult(name: string) {
  resultOpen.value = true
  await nextTick()
  announcement.value = t('wheel.announce', { name: name || '—' })
  // The dialog takes the focus by itself. The bar takes it from the controls that are gone, not
  // from somebody who is busy elsewhere (the settings, the list).
  const active = document.activeElement
  if (!active || active === document.body || active === hub.value || bar.value?.hasFocus())
    bar.value?.focus()
}

function onReveal(spin: Spin) {
  offered.add(spin.id)
  // Announce exactly what the result card shows: an own spin whose list changed meanwhile
  // shows no card, so it is not announced either.
  if (!isAuction.value && !own.spinCurrent) return
  announcement.value = ''
  stopCelebrating()
  if (!spin.game) {
    finish(spin)
    return
  }
  const now = wheelGame.game.value
  // A round of a game that was given up while it turned has no result.
  if (!now || !isRoundOf(now, spin)) return
  const last = isOver(now)
  if (!last) void nextTick(() => (announcement.value = roundText.value))
  // In a battle the wheel picked the winner; the last round of a dropout first takes the loser out.
  if (last && (now.format === 'battle' || reduced.value)) finish(spin)
  else if (!reduced.value) hold(spin, last ? () => finish(spin) : undefined)
}

function hold(spin: Spin, then?: () => void) {
  holding.value = spin.id
  pointer.value?.dip()
  revealTimer = setTimeout(() => {
    revealTimer = undefined
    holding.value = undefined
    if (then && revealed.value?.spin.id === spin.id) then()
  }, RevealDelayMs)
}

/** The winner is known: celebrate, then open the result. */
function finish(spin: Spin) {
  const show = () => {
    if (revealed.value?.spin.id === spin.id) void showResult(revealed.value.name)
  }
  if (reduced.value) {
    show()
    return
  }
  celebrating.value = true
  // After a dropout the winner's own wheel comes first.
  void nextTick(celebrate)
  revealTimer = setTimeout(() => {
    revealTimer = undefined
    celebrating.value = false
    show()
  }, RevealDelayMs)
}

/**
 * The wheel has stopped and its result is about to be shown: the main button would already start
 * the next spin or game, and one more press would lose this result.
 */
const settling = computed(() => celebrating.value || !!holding.value)

const playback = useSpinPlayback(activeSpin, { onFrame, onReveal, reducedMotion: reduced })
watch(canvas, (el) => el?.setRotation(lastRotation))
watch(line, (el) => el?.follow(lastRotation))
const spinning = computed(() => playback.phase.value === 'spinning')

/** Auction slots carry no names: the lot's current one, empty once it is deleted. */
function nameOf(slot: WheelSlot | undefined): string {
  if (!slot) return ''
  return (isAuction.value ? auction.lotById(slot.key)?.name : slot.name) ?? ''
}

// ── commands and games ──
const verifiable = computed(() => wheelSettings.value.verifiable)
const wheelCommand = useWheelCommand(verifiable)
const cancelling = ref(false)
const wheelGame = useWheelGame({
  isAuction,
  restedId: playback.restedId,
  blocked: () => !!blockedReason.value || auction.connection !== 'open',
  send: wheelCommand.send,
  sending: computed(() => (isAuction.value ? wheelCommand.busy.value : own.spinning)),
  spinOwn,
  cancelOwn: async () => {
    try {
      await own.cancelGame()
      return true
    } catch (error) {
      toast.show({ message: commandErrorMessage(error, t, undefined, fmt.num), tone: 'danger' })
      return false
    }
  },
})
const options = computed(() => wheelOptionsOf(wheelSettings.value))

/** A finished game whose lots the user asked to see again. */
const dismissed = ref<string>()
/** The game on show: a running one, or a finished one while its winner stands. */
const game = computed(() => {
  const now = wheelGame.game.value
  if (!now) return null
  const ended = isAuction.value && auction.phase === 'ended'
  if (!isOver(now)) return ended ? null : now
  if (dismissed.value === now.id || !isRoundOf(now, activeSpin.value)) return null
  if (!isAuction.value) return own.spinCurrent ? now : null
  return (ended ? confirmedSpin.value : now.current) ? now : null
})
const gameRunning = computed(() => !!game.value && !isOver(game.value))
/** The lots changed under a running game. */
const gameStale = computed(() => gameRunning.value && !wheelGame.current.value)
const gameName = (key: string) => nameOf(game.value?.slots.find((slot) => slot.key === key))

const nameList = (keys: readonly string[]) => keys.map((key) => gameName(key) || '—').join(', ')
/** What the last round changed; empty while a wheel turns. */
const roundText = computed(() => {
  const now = game.value
  const spin = activeSpin.value
  if (!now || !spin || spinning.value || wheelGame.turning.value || !isRoundOf(now, spin)) return ''
  if (isOver(now) && holding.value !== spin.id)
    return t('wheelGame.finished', { name: nameOf(now.left[0]) || '—' })
  const result = roundResult(now, spin)
  if (result.kind === 'dropped')
    return t('wheelGame.droppedOut', { name: gameName(result.key) || '—' })
  const names = { winner: gameName(result.winner) || '—', losers: nameList(result.losers) }
  return hideAmounts.value
    ? t('wheelGame.duelWonHidden', names)
    : t('wheelGame.duelWon', { ...names, points: fmt.num(result.points) })
})

/** The round that turns, or the last one played (the first before it is spun). */
const roundLabel = computed(() => {
  const now = game.value
  if (!now) return ''
  const n = roundText.value ? now.round : now.round + 1
  const round = t('wheelGame.round', {
    round: fmt.num(Math.min(Math.max(1, n), now.rounds)),
    rounds: fmt.num(now.rounds),
  })
  return `${round} · ${t('wheelGame.left', { n: fmt.num(now.left.length) })}`
})

const givingUp = ref(false)

async function giveUp() {
  if (cancelling.value) return
  cancelling.value = true
  const done = await wheelGame.giveUp()
  cancelling.value = false
  if (!done) return
  toast.show({ message: t('wheelGame.givenUp') })
  focusSpin()
}

function showAll() {
  dismissed.value = game.value?.id
  focusSpin()
}

/** The button that was pressed goes away: the main one takes the focus. */
function focusSpin() {
  void nextTick(() => document.querySelector<HTMLElement>('[data-wheel-main]')?.focus())
}

// ── lots off the wheel (auction) ──
const lotCommand = useCommand()
const offLots = computed(() =>
  auction.orderedLots.filter((lot) => auction.wheelOut.includes(lot.id)),
)
const onWheel = computed(() =>
  auction.orderedLots.filter((lot) => lot.effective > 0 && !auction.wheelOut.includes(lot.id)),
)
const takeOff = computed(() => {
  if (!isAuction.value || !auctionLive.value) return undefined
  if (gameRunning.value || spinning.value) return 'locked'
  return game.value ? undefined : 'on'
})
/** The lot this tab moved: its button is in the other list now, and focus follows it. */
let moved: string | undefined

async function setOnWheel(lotId: string, out: boolean) {
  if (takeOff.value === 'locked' || lotCommand.busy.value) return
  moved = lotId
  if (!(await lotCommand.run('wheel.exclude', { lotId, out }))) moved = undefined
}
watch(
  () => auction.wheelOut,
  async () => {
    const lotId = moved
    if (!lotId) return
    moved = undefined
    await nextTick()
    const buttons = document.querySelectorAll<HTMLElement>('[data-wheel-lot]')
    ;[...buttons].find((el) => el.dataset['wheelLot'] === lotId)?.focus()
  },
)

// ── what the wheel shows ──
/** The auction ended by confirming this spin. */
const confirmedSpin = computed(() => {
  const winner = auction.meta?.winner
  const spin = auction.spin
  return !!spin && !!winner && pickedByWheel(winner.method) && winner.spinSeq === spin.seq
})
const showSpinLayout = computed(() => {
  const spin = activeSpin.value
  if (!spin) return false
  if (spinning.value || holding.value === spin.id) return true
  if (game.value)
    return game.value.format === 'battle' && isOver(game.value) && isRoundOf(game.value, spin)
  // A round says nothing without its game (given up, or put away by the user).
  if (spin.game) return false
  return isAuction.value ? spin.current || confirmedSpin.value : own.spinCurrent
})
const model = computed<WheelModel>(() => {
  const spin = activeSpin.value
  if (spin && showSpinLayout.value)
    return spinModel(spin, isAuction.value ? auction.lotById : undefined)
  const dividing = wheelSettings.value.dividing
  if (game.value)
    // Only duels are cut into pieces, as the server does.
    return gameModel(
      nextWheel(game.value),
      game.value.format === 'battle' && !isOver(game.value) ? dividing : 1,
      nameOf,
    )
  return isAuction.value
    ? lotsModel(auction.orderedLots, dividing, auction.wheelOut)
    : itemsModel(own.items, dividing)
})
const wheelLabel = computed(() =>
  model.value.segments.length === 0
    ? t('wheel.emptyWheel')
    : t('wheel.wheelLabel', { n: fmt.num(model.value.slots.length) }, model.value.slots.length),
)

// ── the result ──
const revealed = computed(() => {
  const spin = activeSpin.value
  if (!spin || playback.phase.value !== 'done' || playback.restedId.value !== spin.id) return null
  if (!isAuction.value && !own.spinCurrent) return null
  const now = wheelGame.game.value
  if (spin.game) {
    // Only the last round has a winner, and it is the lot that is left.
    if (!now || !isOver(now) || !isRoundOf(now, spin)) return null
    const winner = now.left[0]
    const weight = weightAtStart(now, winner?.key ?? '')
    return {
      spin,
      name: nameOf(winner),
      weight,
      total: now.total,
      atOrBelow: atOrBelowAtStart(now, weight),
      current: now.current,
      game: { format: now.format, rounds: now.round },
      seal: now.seal,
    }
  }
  // A game was started after this spin, which cannot be confirmed any more: its dialogs close.
  if (now && !isOver(now)) return null
  const slot = spin.slots[spin.winnerIndex]
  return {
    spin,
    name: nameOf(slot),
    weight: slot?.weight ?? 0,
    total: spin.total,
    atOrBelow: spin.atOrBelow,
    current: spin.current,
    game: undefined,
    seal: spin.seal,
  }
})
const winnerSlot = computed(() => {
  if (!revealed.value || holding.value) return undefined
  if (showSpinLayout.value) return revealed.value.spin.winnerIndex
  return game.value ? 0 : undefined
})
/**
 * The result is on show: a dialog, or the phone's bar. Hiding it keeps it on the page (reopen from
 * the toolbar, or from "⋯").
 */
const resultOpen = ref(false)
/** The phone's "Details": the same dialog over the result in the bar. */
const detailsOpen = ref(false)
const dialogOpen = computed({
  get: () => (compact.value ? detailsOpen.value : resultOpen.value),
  set: (open) => {
    if (compact.value) detailsOpen.value = open
    else resultOpen.value = open
  },
})
/** Spins whose result was put on show by itself, once. */
const offered = new Set<string>()
const settle = useSettleStore()
/** The result waits behind the settle dialog, to open when it closes. */
let resultAfterSettle = false
watch(revealed, (now) => {
  if (now) return
  resultOpen.value = false
  detailsOpen.value = false
  stopCelebrating()
})
watch(resultOpen, (open) => {
  if (!open) detailsOpen.value = false
})
// The other wheel's result is not this one's (M3 review M19).
watch(sourceModel, () => {
  resultOpen.value = false
  stopCelebrating()
  resultAfterSettle = false
})
const auctionLive = computed(() => auction.phase === 'live')
const stale = computed(
  () => isAuction.value && auctionLive.value && !!revealed.value && !revealed.value.current,
)

// A phone drops pages from memory and loads them again: a winner that waits to be confirmed is
// on show then too.
watch(
  () => revealed.value?.spin.id,
  (id) => {
    if (!id || offered.has(id)) return
    offered.add(id)
    if (compact.value && isAuction.value && auctionLive.value && revealed.value?.current)
      resultOpen.value = true
  },
  { immediate: true },
)

// ── why the wheel cannot spin ──
const timerRunning = computed(() => auction.timer?.state === 'running')
const waiting = computed(() => auction.pending.length)
type Way = 'queue' | 'timer' | 'history' | 'board' | 'lots' | 'addName' | 'retry'
/** Why the wheel cannot spin, and what helps (WH-05). */
const block = computed<{ reason: string; way?: Way } | undefined>(() => {
  if (isAuction.value) {
    if (auction.phase === 'ended') return { reason: t('wheel.reasons.ended'), way: 'history' }
    if (auction.phase !== 'live') return { reason: t('wheel.reasons.loading') }
    if (timerRunning.value) return { reason: t('wheel.reasons.timerRunning'), way: 'timer' }
    // Bids that come in during a game wait; its rounds go on.
    if (wheelGame.playable.value) return undefined
    if (waiting.value > 0) {
      const after = revealed.value?.game && !stale.value
      return {
        reason: t(
          after ? 'wheelGame.waitingAfter' : 'wheel.reasons.queue',
          { n: fmt.num(waiting.value) },
          waiting.value,
        ),
        way: 'queue',
      }
    }
    if (spinning.value) return undefined
    const off = offLots.value.length > 0
    if (onWheel.value.length === 0)
      return { reason: t('wheel.reasons.empty'), way: off ? 'lots' : 'board' }
    if (needsTwo.value && onWheel.value.length < 2)
      return { reason: t('wheelGame.needsTwo'), way: off ? 'lots' : undefined }
    return undefined
  }
  // The own list's own words (M3 review L20): no auction is involved here.
  if (own.phase === 'error') return { reason: t('wheel.reasons.ownFailed'), way: 'retry' }
  if (own.phase !== 'ready') return { reason: t('wheel.reasons.ownLoading') }
  if (wheelGame.playable.value) return undefined
  if (own.items.length === 0) return { reason: t('wheel.reasons.ownEmpty'), way: 'addName' }
  if (needsTwo.value && own.items.length < 2)
    return { reason: t('wheelGame.needsTwoOwn'), way: 'addName' }
  return undefined
})
const blockedReason = computed(() => block.value?.reason)
/** The next press starts a game (or starts a stopped one again). */
const needsTwo = computed(() => gameStale.value || options.value.format !== 'normal')
const sending = wheelGame.busy
/** What is on keeps its format until it is over (or given up). */
const formatLocked = computed(() => gameRunning.value || spinning.value || sending.value)

/** The one main action: the next round, a new game, or a normal spin. */
async function spin() {
  if (!canSpin.value) return
  // Pressed from down in the lists: the wheel comes into view.
  if (compact.value && window.scrollY > 0)
    window.scrollTo({ top: 0, behavior: reduced.value ? 'auto' : 'smooth' })
  if (wheelGame.playable.value) {
    await wheelGame.next()
    return
  }
  const { format, group, show } = options.value
  const stopped = gameStale.value ? wheelGame.game.value : null
  if (stopped) await wheelGame.start(stopped.format, stopped.group, show)
  else if (format !== 'normal') await wheelGame.start(format, group, show)
  else if (isAuction.value) await wheelCommand.send('wheel.spin', {})
  else await spinOwn()
}

async function spinOwn(
  round: { start?: OwnGameStart; game?: string } = {},
  quiet: readonly string[] = [],
): Promise<OwnSpinResult | Refused | 'failed'> {
  let retrying: number | undefined
  try {
    const result = await own.spinList({
      ...round,
      onRetry: () => {
        retrying ??= toast.show({ message: t('commandErrors.retrying'), duration: 0 })
      },
    })
    return result ?? { refused: CodeSpinInProgress }
  } catch (error) {
    if (isApiError(error) && quiet.includes(error.code)) return { refused: error.code }
    // Pending edits that could not be saved were already explained by the store's notice.
    if (!(error instanceof OwnWheelSaveError))
      toast.show({ message: ownSpinErrorMessage(error), tone: 'danger' })
    return 'failed'
  } finally {
    if (retrying !== undefined) toast.dismiss(retrying)
  }
}

const spinLabel = computed(() => {
  if (spinning.value) return t('wheel.spinning')
  if (wheelGame.playable.value) return t('wheelGame.nextRound')
  // Its last word stays until the result is there.
  if (settling.value) return revealed.value?.game ? t('wheelGame.nextRound') : t('wheel.spin')
  if (gameStale.value) return t('wheelGame.startAgain')
  return options.value.format === 'normal' ? t('wheel.spin') : t('wheelGame.start')
})

function ownSpinErrorMessage(error: unknown): string {
  if (isApiError(error, CodeConflict)) return t('ownList.conflict')
  if (isApiError(error, CodeSpinStale)) return t('ownList.spinStale')
  return commandErrorMessage(error, t, undefined, fmt.num)
}

function pauseTimer() {
  void pauseCommand.run('timer.pause', {})
}

function goToQueue() {
  void router.push({ path: '/', query: { focus: 'queue' } })
}

const ways = computed<Record<Way, Omit<WayOut, 'id'>>>(() => ({
  queue: { label: t('wheel.goToQueue'), test: 'wheel-go-queue' },
  timer: {
    label: t('wheel.pauseTimer'),
    icon: 'pause',
    busy: pauseCommand.busy.value,
    test: 'wheel-pause-timer',
  },
  history: { label: t('wheel.openHistory'), icon: 'clock', test: 'wheel-history' },
  board: { label: t('wheel.backToBoard'), test: 'wheel-to-board' },
  lots: { label: t('wheelGame.bar.putLotsBack'), test: 'wheel-to-lots' },
  addName: { label: t('wheelGame.bar.addName'), icon: 'plus', test: 'wheel-add-name' },
  retry: { label: t('common.retry'), icon: 'refresh', test: 'wheel-retry' },
}))
/** What the main button does while spinning is blocked. */
const way = computed<WayOut | undefined>(() => {
  const id = block.value?.way
  return id && { id, ...ways.value[id] }
})

function takeWay(id: string) {
  const go: Record<Way, () => void> = {
    queue: goToQueue,
    timer: pauseTimer,
    history: openHistory,
    board: () => void router.push('/'),
    lots: () => showSection('off-wheel-title'),
    // Straight from the press: a phone opens its keyboard only then.
    addName: () => document.querySelector<HTMLElement>('[data-test="own-add"] input')?.focus(),
    retry: reloadOwn,
  }
  go[id as Way]()
}

/** Down to a list under the wheel. */
function showSection(headingId: string) {
  const heading = document.getElementById(headingId)
  heading?.focus({ preventScroll: true })
  heading?.scrollIntoView({ block: 'start', behavior: reduced.value ? 'auto' : 'smooth' })
}

/** "12 s" or "8–16 s", plus "×2" when dividing. */
const durationChip = computed(() => {
  if (gameRunning.value || options.value.format !== 'normal')
    return t('wheel.durationShort', { seconds: fmt.num(wheelSettings.value.roundMs / 1000) })
  const duration = wheelSettings.value.duration
  const text =
    duration.mode === 'random'
      ? t('wheel.durationRangeShort', {
          min: fmt.num(duration.minMs / 1000),
          max: fmt.num(duration.maxMs / 1000),
        })
      : t('wheel.durationShort', { seconds: fmt.num(duration.fixedMs / 1000) })
  const dividing = wheelSettings.value.dividing
  return dividing > 1 ? `${text} · ×${fmt.num(dividing)}` : text
})
/** Toolbar chip: "Normal · 3 s". A game that is on keeps its format, whatever is set for the next. */
const settingsChip = computed(
  () =>
    `${formatName(gameRunning.value ? game.value!.format : options.value.format)} · ${durationChip.value}`,
)
const settingsOpen = ref(false)

// ── verifiable random (auction wheel) ──
/** The seal of what is on now, else of the next spin; null while it is made. */
const seal = computed<Seal | null | undefined>(() => {
  if (!isAuction.value) return undefined
  if (gameRunning.value) return game.value?.seal ?? undefined
  if (spinning.value) return activeSpin.value?.seal ?? undefined
  if (!auctionLive.value) return undefined
  return auction.seal ?? (verifiable.value ? null : undefined)
})
const checkedSeal = computed(() => (isAuction.value ? revealed.value?.seal : undefined))

async function copySeal() {
  if (!seal.value) return
  try {
    await navigator.clipboard.writeText(seal.value.hash)
    toast.show({ message: t('wheelGame.seal.copied'), tone: 'success' })
  } catch {
    toast.show({ message: t('wheelGame.seal.copyFailed'), tone: 'danger' })
  }
}

const status = computed(() => {
  if (spinning.value) return t('wheel.status.spinning')
  if (revealed.value && !stale.value)
    return t('wheel.status.winner', { name: revealed.value.name || '—' })
  if (game.value) return t(`wheelGame.format.${game.value.format}`)
  return isAuction.value ? t('wheel.status.weighted') : t('wheel.status.own')
})
const subtitle = computed(() =>
  isAuction.value
    ? t('wheel.subtitleAuction', {
        name: auction.meta?.name ?? '',
        lots: fmt.count('lots', game.value?.slots.length ?? model.value.slots.length),
        status: status.value,
      })
    : t('wheel.subtitleOwn', {
        items: fmt.count('items', own.items.length),
        status: status.value,
      }),
)

// ── spin controls ──
const reasonId = useId()
const canSpin = computed(
  () => !blockedReason.value && !spinning.value && !settling.value && !sending.value,
)
/** With the result in the bar the hub waits, as under the dialog: a stray tap would lose it. */
const hubReady = computed(() => canSpin.value && !(compact.value && resultOpen.value))
/** Not while the wheel turns: then the main button says how long. */
const shownReason = computed(() =>
  spinning.value || settling.value ? undefined : blockedReason.value,
)

/** Under the title of the wide page: why the wheel cannot spin, else what is on it. */
const headLine = computed<{ text: string; test: string; icon?: IconName }>(() => {
  if (shownReason.value && auction.phase === 'ended' && isAuction.value)
    return {
      text: `${shownReason.value} ${subtitle.value}`,
      test: 'wheel-spin-reason',
      icon: 'flag',
    }
  if (shownReason.value)
    return { text: shownReason.value, test: 'wheel-spin-reason', icon: 'alert-triangle' }
  if (gameStale.value)
    return {
      text: t(isAuction.value ? 'wheelGame.stale' : 'wheelGame.staleOwn'),
      test: 'game-stale',
      icon: 'alert-triangle',
    }
  return { text: subtitle.value, test: 'wheel-subtitle' }
})

// ── the line above the wheel ──
interface Line {
  under: boolean
  text?: string
  tail?: string
  test?: string
}
const wideLine = computed<Line>(() => {
  const test = game.value ? 'game-result' : undefined
  // Without motion the wheel stands still: the lot under the pointer would look like the result.
  if (spinning.value) return { under: !reduced.value, text: '', test }
  if (game.value) return { under: false, text: roundText.value, test }
  return { under: settling.value || model.value.slots.length === 1 }
})
const phoneLine = computed<Line>(() => {
  if ((spinning.value && !reduced.value) || settling.value) return { under: true }
  if (resultOpen.value && revealed.value) return { under: false, text: t('wheel.showResult') }
  if (gameRunning.value && game.value)
    return {
      under: false,
      text: `${formatName(game.value.format)} · ${roundLabel.value}`,
      test: 'game-round',
    }
  if (revealed.value && !stale.value)
    return {
      under: false,
      text: t('wheelGame.bar.winner', { name: revealed.value.name || '—' }),
      test: 'wheel-subtitle',
    }
  if (model.value.slots.length === 1 && !spinning.value) return { under: true }
  return {
    under: false,
    text: isAuction.value ? (auction.meta?.name ?? '') : t('wheelGame.bar.ownList'),
    tail: ` · ${
      isAuction.value
        ? fmt.count('lots', model.value.slots.length)
        : fmt.count('items', own.items.length)
    }`,
    test: 'wheel-subtitle',
  }
})
const topLine = computed(() => (compact.value ? phoneLine.value : wideLine.value))

// ── the phone's bar ──
const formatName = (format: GameFormat | 'normal') =>
  t(
    `wheelGame.format.${format === 'battle' ? 'battleShort' : format === 'dropoutClassic' ? 'dropout' : format}`,
  )
/** The format is chosen in the spin settings: the button that starts a game says which one. */
const barSpinLabel = computed(() =>
  spinLabel.value === t('wheelGame.start')
    ? `${spinLabel.value} · ${formatName(options.value.format)}`
    : spinLabel.value,
)
const shownPhase = computed(() =>
  spinning.value ? 'turning' : settling.value ? 'stopped' : undefined,
)
/** One line above the buttons. */
const barLine = computed<{ text: string; warning?: boolean; test?: string }>(() => {
  if (shownReason.value)
    return { text: shownReason.value, warning: true, test: 'wheel-spin-reason' }
  if (gameStale.value)
    return {
      text: t(isAuction.value ? 'wheelGame.stale' : 'wheelGame.staleOwn'),
      warning: true,
      test: 'game-stale',
    }
  // The line above the wheel shows the lot under the pointer.
  if (gameRunning.value && spinning.value && topLine.value.under)
    return { text: roundLabel.value, test: 'game-round' }
  if (gameRunning.value && roundText.value) return { text: roundText.value, test: 'game-result' }
  if (seal.value === null) return { text: t('wheelGame.seal.preparing') }
  if (seal.value) return { text: t('wheelGame.seal.fair') }
  return { text: isAuction.value ? t('wheel.status.weighted') : t('wheel.status.own') }
})

const winner = computed<WheelWinner | undefined>(() => {
  const now = revealed.value
  if (!now) return undefined
  return {
    source: isAuction.value ? 'auction' : 'own',
    name: now.name,
    weight: now.weight,
    total: now.total,
    hidden: hideAmounts.value,
    canConfirm:
      isAuction.value && auctionLive.value && now.current && !(now.game && waiting.value > 0),
    stale: stale.value,
    ended: isAuction.value && confirmedSpin.value,
    respinBlocked: !!blockedReason.value,
    respinBusy: sending.value,
    game: now.game,
    waiting: isAuction.value ? waiting.value : 0,
  }
})

/** Everything that is not needed for the next spin. */
const menu = computed<MenuItem[]>(() => {
  const items: MenuItem[] = [
    {
      id: 'settings',
      label: t('wheel.settingsOpen', {
        value: `${formatName(options.value.format)} · ${durationChip.value}`,
      }),
      icon: 'sliders',
      test: 'wheel-settings-open',
    },
  ]
  if (revealed.value && !settling.value && !resultOpen.value)
    items.push({
      id: 'result',
      label: t('wheelGame.bar.lastResult'),
      icon: 'trophy',
      test: 'wheel-show-result',
    })
  if (!deciding.value && !editorFirst.value)
    items.push({
      id: 'lots',
      label: t('wheelGame.bar.lots'),
      icon: 'target',
      test: 'wheel-to-slots',
    })
  if (seal.value)
    items.push({ id: 'copy', label: t('wheelGame.seal.copy'), icon: 'link', test: 'seal-copy' })
  if (gameRunning.value)
    items.push({
      id: 'giveUp',
      label: t('wheelGame.giveUp'),
      icon: 'flag',
      danger: true,
      disabled: cancelling.value,
      test: 'game-give-up',
    })
  else if (game.value)
    items.push({
      id: 'showAll',
      label: t('wheelGame.showAll'),
      icon: 'undo',
      test: 'game-show-all',
    })
  return items
})

async function act(id: string) {
  if (id === 'settings') settingsOpen.value = true
  else if (id === 'lots') showSection('wheel-slots-title')
  else if (id === 'copy') void copySeal()
  else if (id === 'giveUp') givingUp.value = true
  else if (id === 'showAll') showAll()
  else {
    resultOpen.value = true
    await nextTick()
    bar.value?.focus()
  }
}

// ── an empty own list ──
/** On a phone the list to fill comes first, and no empty wheel (WH-09). */
const editorFirst = computed(
  () =>
    compact.value &&
    !isAuction.value &&
    own.phase === 'ready' &&
    own.items.length === 0 &&
    model.value.segments.length === 0,
)
// The first name brings the wheel in above the list: the field in use stays where it is.
watch(editorFirst, async () => {
  const field = document.activeElement
  if (!field?.closest('[data-test="own-list"]')) return
  const before = field.getBoundingClientRect().top
  await nextTick()
  window.scrollBy({ top: field.getBoundingClientRect().top - before, behavior: 'instant' })
})

// ── confirm ──
const confirmOpen = ref(false)
// Safari does not focus a pressed button, so a closed dialog has nothing to give the focus back to.
watch([detailsOpen, confirmOpen], async ([details, confirming]) => {
  if (details || confirming || !resultOpen.value) return
  await nextTick()
  const active = document.activeElement
  // Nowhere, or still in the dialog that fades out.
  if (!active || active === document.body || active.closest('[role="dialog"]')) bar.value?.focus()
})

// The button that opened the result dialog may be gone (it was reopened by the confirmation).
watch(dialogOpen, async (open) => {
  if (open || compact.value || confirmOpen.value) return
  await nextTick()
  const active = document.activeElement
  // Nowhere, or still in the dialog that fades out.
  if (!active || active === document.body || active.closest('[role="dialog"]')) focusSpin()
})

// A newer spin replaces the one being confirmed: close the dialog for good (it must never
// reopen for the next result) and put focus back on the Spin button.
watch(
  () => revealed.value?.spin.id,
  async () => {
    if (!confirmOpen.value) return
    confirmOpen.value = false
    await nextTick()
    document.querySelector<HTMLElement>('[data-wheel-main]')?.focus()
  },
)

// Confirmed (here or in another tab): show the result again, now saying the auction ended.
// Only over the auction wheel, and never over the settle dialog (M3 review M19): one modal at
// a time; the result follows once the redemptions are dealt with.
watch(confirmedSpin, (now, before) => {
  if (!now || before || !revealed.value || !isAuction.value) return
  if (settle.open) resultAfterSettle = true
  else resultOpen.value = true
})
watch(
  () => settle.open,
  (open) => {
    if (open) {
      if (resultOpen.value) resultAfterSettle = true
      resultOpen.value = false
      return
    }
    if (!resultAfterSettle) return
    resultAfterSettle = false
    if (revealed.value && isAuction.value) resultOpen.value = true
  },
)

function openHistory() {
  if (auction.current) void router.push(`/history/${auction.current.id}`)
}

const stage = ref<HTMLElement>()
const stageTop = useStageTop(stage, () => spinning.value || gameRunning.value)

// ── lifecycle ──
watch(
  () => own.notice,
  (notice) => {
    if (!notice) return
    if (notice.kind === 'conflict')
      toast.show({ message: t('ownList.conflict'), tone: 'danger', duration: 10000 })
    else if (notice.kind === 'gameEnded') {
      if (!isAuction.value) toast.show({ message: t('ownList.gameEnded'), duration: 10000 })
    } else if (notice.kind === 'tooBig')
      toast.show({ message: t('ownList.tooBig'), tone: 'danger', duration: 10000 })
    else
      toast.show({
        message: `${t('ownList.saveFailed')} ${commandErrorMessage(notice.error, t, undefined, fmt.num)}`,
        tone: 'danger',
        actionLabel: t('common.retry'),
        onAction: () => void own.flush().catch(() => {}),
      })
  },
)

function retryConnection() {
  getRealtimeClient().reconnect()
}

function reloadOwn() {
  void own.load().catch(() => {})
}

let releaseOwn: (() => void) | undefined
let releaseSocket: (() => void) | undefined

onMounted(() => {
  if (auction.phase === 'idle' || auction.phase === 'none' || auction.phase === 'error')
    void auction.load().catch(() => {})
  void settingsStore.ensureLoaded().catch(() => {})
  releaseOwn = own.activate()
  // Own-list spins arrive as user messages, also without a followed auction.
  releaseSocket = getRealtimeClient().hold()
  void own
    .load()
    .catch(() => {})
    .then(() => {
      if (!clockKnown.value) loadedSpin = own.spin?.id
    })
})

onBeforeUnmount(() => {
  stopCelebrating()
  auction.leave()
  releaseOwn?.()
  releaseSocket?.()
})
</script>

<template>
  <AppShell wide>
    <div class="wheel" :class="[`wheel--${layout}`, { 'wheel--compact': compact }]">
      <div class="wheel__notices">
        <ConnectionBanner :status="auction.connection" @retry="retryConnection" />
        <SettingsFailedNotice />
      </div>

      <WheelTopRow
        v-if="compact"
        v-model="sourceModel"
        class="wheel__top"
        :sources="sourceOptions"
        :menu="menu"
        @select="act"
      />
      <header v-else class="wheel__header">
        <RouterLink to="/" class="wheel__back" :aria-label="t('wheel.backToBoard')">
          <AIcon name="chevron-left" :size="18" />
        </RouterLink>
        <div class="wheel__title">
          <h1 class="a-text-h1" data-testid="truncation-check">{{ t('wheel.title') }}</h1>
          <!-- Two lines have their room: the wheel does not move when a reason comes. -->
          <p
            v-if="!deciding"
            class="wheel__subtitle a-num"
            :class="{ 'wheel__subtitle--note': headLine.icon }"
            :title="headLine.text"
          >
            <AIcon v-if="headLine.icon" :name="headLine.icon" :size="16" />
            <span
              :id="shownReason ? reasonId : undefined"
              class="wheel__subtitle-text"
              :data-test="headLine.test"
              >{{ headLine.text }}</span
            >
          </p>
        </div>
        <ASegmented
          v-model="sourceModel"
          :options="sourceOptions"
          :label="t('wheel.sourceLabel')"
          data-test="wheel-source"
        />
        <div
          v-if="!deciding"
          class="wheel__toolbar"
          role="toolbar"
          :aria-label="t('wheel.controls')"
        >
          <button
            type="button"
            class="wheel__chip a-num"
            :title="t('wheel.settingsTitle')"
            :aria-label="t('wheel.settingsOpen', { value: settingsChip })"
            data-test="wheel-settings-open"
            @click="settingsOpen = true"
          >
            <AIcon name="sliders" :size="16" />
            {{ settingsChip }}
          </button>
          <SpinButton
            :label="spinLabel"
            :blocked="!!blockedReason || settling"
            :describedby="shownReason ? reasonId : undefined"
            :busy="sending"
            :way="way"
            :phase="shownPhase"
            :clock="playback"
            @spin="spin"
            @way="takeWay"
          />
        </div>
      </header>

      <div class="wheel__notices">
        <ABanner
          v-if="source === 'auction' && auction.phase === 'none'"
          tone="info"
          data-test="wheel-no-auction"
        >
          {{ t('wheel.noLive') }}
        </ABanner>
        <ABanner v-if="!compact && !isAuction && own.phase === 'error'" tone="danger">
          {{ t('wheel.loadFailed') }}
        </ABanner>
      </div>

      <section
        v-if="deciding"
        class="wheel__deciding"
        aria-busy="true"
        :aria-label="t('wheel.loading')"
        data-test="wheel-loading"
      >
        <ASkeleton shape="circle" width="100%" height="auto" class="wheel__skeleton" />
      </section>
      <div v-else class="wheel__layout">
        <aside class="wheel__side" :class="{ 'wheel__side--own': !isAuction }">
          <GameNotes
            v-if="compact && game"
            :game="game"
            :waiting="isAuction && gameRunning ? waiting : 0"
          />
          <section
            v-if="!isAuction && own.phase === 'loading'"
            class="wheel__loading"
            aria-busy="true"
            :aria-label="t('wheel.loading')"
          >
            <ASkeleton v-for="n in 4" :key="n" shape="block" height="34px" />
          </section>
          <OwnListEditor
            v-if="!isAuction && own.phase === 'ready'"
            :locked="spinning || gameRunning"
            :locked-reason="gameRunning ? t('wheelGame.listLocked') : undefined"
          />
          <WheelSlotList
            v-if="!editorFirst"
            :model="model"
            :hidden="hideAmounts"
            :winner="winnerSlot"
            :game="game"
            :name-of="gameName"
            :hide-out="wheelSettings.hideOut"
            :take-off="takeOff"
            @take-off="setOnWheel($event, true)"
          />
          <OffWheelList
            v-if="isAuction && auctionLive && offLots.length > 0"
            :lots="offLots"
            :locked="takeOff === 'locked'"
            @put-back="setOnWheel($event, false)"
          />
        </aside>

        <section v-if="!editorFirst" class="wheel__stage-card" :aria-label="t('wheel.title')">
          <!-- What was said about the last round, or the lot under the pointer: over the wheel on a
               phone, in the corner beside it on a wide page. Neither moves it. -->
          <div class="wheel__about">
            <template v-if="!compact && game">
              <p class="wheel__format">{{ t(`wheelGame.format.${game.format}`) }}</p>
              <p class="wheel__round a-num" data-test="game-round">{{ roundLabel }}</p>
            </template>
            <WheelLine
              ref="line"
              class="wheel__line"
              :model="model"
              :flow="!compact"
              missing-name="—"
              v-bind="topLine"
            />
          </div>
          <div v-if="!compact" class="wheel__actions" data-test="wheel-game">
            <GamePanel
              v-if="game"
              :running="gameRunning"
              :stale="gameStale"
              :auto="wheelGame.auto.value"
              :giving-up="cancelling"
              @toggle-auto="wheelGame.toggleAuto"
              @give-up="givingUp = true"
              @show-all="showAll"
            />
            <AButton
              v-if="!gameRunning"
              size="sm"
              variant="secondary"
              icon-start="trophy"
              :class="{ 'wheel__result--none': !revealed || settling }"
              :disabled="!revealed || settling"
              data-test="wheel-show-result"
              @click="resultOpen = true"
            >
              {{ t('wheel.showResult') }}
            </AButton>
          </div>
          <div
            ref="stage"
            class="wheel__stage"
            :style="stageTop === undefined ? undefined : { '--wheel-top': `${stageTop}px` }"
          >
            <WheelCanvas
              ref="canvas"
              :model="model"
              :label="wheelLabel"
              missing-name="—"
              :focus="resultOpen || celebrating ? winnerSlot : undefined"
              :motion="!reduced && !spinning"
              @shatter="effects?.shatter($event)"
            />
            <WheelPointer ref="pointer" :model="model" :reduced="reduced" />
            <button
              ref="hub"
              type="button"
              class="wheel__hub"
              :class="{
                'wheel__hub--ready': hubReady,
                'wheel__hub--text': wheelSettings.centerImage.kind === 'none',
              }"
              :aria-label="spinLabel"
              :aria-disabled="hubReady ? undefined : 'true'"
              :aria-describedby="shownReason ? reasonId : undefined"
              data-test="wheel-hub"
              @click="hubReady && spin()"
            >
              <span v-if="wheelSettings.centerImage.kind === 'none'" aria-hidden="true">
                {{ spinning ? '' : t('wheel.hubLabel') }}
              </span>
              <CenterImage v-else :image="wheelSettings.centerImage" />
            </button>
            <WheelEffects ref="effects" :reduced="reduced" />
            <pre
              v-if="debug"
              ref="debugEl"
              class="wheel__debug"
              aria-hidden="true"
              data-test="wheel-debug"
            />
          </div>
          <template v-if="!compact">
            <div v-if="game" class="wheel__notes">
              <GameNotes :game="game" :waiting="isAuction && gameRunning ? waiting : 0" />
            </div>
            <SealPanel
              v-if="seal !== undefined || checkedSeal"
              class="wheel__seal"
              :seal="seal"
              :checked="checkedSeal"
              @copy="copySeal"
            />
          </template>
        </section>
      </div>

      <WheelBar
        v-if="compact && !deciding"
        ref="bar"
        class="wheel__bar"
        :text="barLine.text"
        :warning="barLine.warning"
        :test="barLine.test"
        :reason-id="reasonId"
        :reason="shownReason"
        :seal="seal"
        :auto="gameRunning && !gameStale ? wheelGame.auto.value : undefined"
        :spin-label="barSpinLabel"
        :blocked="!!blockedReason || settling"
        :busy="sending"
        :way="way"
        :phase="shownPhase"
        :clock="playback"
        :winner="resultOpen ? winner : undefined"
        :checked="checkedSeal"
        @spin="spin"
        @way="takeWay"
        @toggle-auto="wheelGame.toggleAuto"
        @respin="spin"
        @confirm="confirmOpen = true"
        @close-result="resultOpen = false"
        @details="detailsOpen = true"
        @history="openHistory"
      />

      <div class="a-visually-hidden" aria-live="polite" data-test="wheel-announcer">
        {{ announcement }}
      </div>

      <WinnerReveal
        v-if="revealed && winner"
        v-model:open="dialogOpen"
        v-bind="winner"
        :at-or-below="revealed.atOrBelow"
        :seq="isAuction ? revealed.spin.seq : undefined"
        :duration-ms="revealed.spin.durationMs"
        :waiting="revealed.game ? winner.waiting : 0"
        :respin-label="options.format === 'normal' ? undefined : t('wheelGame.playAgain')"
        @respin="spin"
        @go-to-queue="goToQueue"
        @confirm="confirmOpen = true"
        @history="openHistory"
      />
      <ConfirmWinnerDialog
        v-if="revealed && isAuction"
        v-model:open="confirmOpen"
        :spin="revealed.spin"
        :name="revealed.name"
        :weight="revealed.weight"
        :total="revealed.total"
        :hidden="hideAmounts"
        @respin="spin"
        @go-to-queue="goToQueue"
      />
      <GiveUpDialog v-model:open="givingUp" @confirm="giveUp" />
      <SpinSettingsDialog v-model:open="settingsOpen" :format-locked="formatLocked" />
    </div>
  </AppShell>
</template>

<style scoped>
.wheel {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.wheel__header {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-3) var(--space-4);
  padding: var(--space-1) var(--space-1) 0;
}

.wheel__back {
  display: flex;
  flex: 0 0 auto;
  align-items: center;
  justify-content: center;
  width: var(--control-height-md);
  height: var(--control-height-md);
  border-radius: var(--radius-control);
  background: var(--color-surface);
  color: var(--color-text);
}

.wheel__title {
  flex: 1 1 240px;
  min-width: 0;
}

.wheel__title h1 {
  line-height: 1;
}

/* The lots and the winner come first, the auction's name may be cut (WH-12): the result shows a
   long winner in full. */
.wheel__subtitle {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  height: 32px;
  margin-top: var(--space-0-5);
  color: var(--color-text-2);
  line-height: 16px;
}

.wheel__subtitle--note {
  color: var(--color-text);
}

.wheel__subtitle--note :deep(svg) {
  flex: none;
  color: var(--color-warning);
}

.wheel__subtitle-text {
  display: -webkit-box;
  min-width: 0;
  overflow: hidden;
  overflow-wrap: anywhere;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  line-clamp: 2;
}

.wheel__toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-1-5);
  border-radius: var(--radius-banner);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.wheel__chip {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  height: var(--control-height-md);
  padding: 0 var(--space-3-5);
  border: 0;
  border-radius: var(--radius-control);
  background: var(--color-surface-2);
  color: var(--color-text);
  font: inherit;
  font-weight: var(--font-weight-medium);
  cursor: pointer;
}

.wheel__chip:hover {
  background: var(--color-surface-3);
}

.wheel__result--none {
  visibility: hidden;
}

.wheel__notices {
  display: contents;
}

.wheel__side {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  min-width: 0;
}

.wheel__stage-card {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  min-width: 0;
  /*
   * The canvas turns with a CSS transform; a turned square's box is up to √2 larger and would
   * add page scrollbars that come and go during a spin. Clip it here (not on the stage, which
   * would cut off the pointer above the rim). `clip` makes no scroll container.
   */
  overflow: clip;
  border-radius: var(--radius-xl);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.wheel__stage {
  position: relative;
}

.wheel__hub {
  position: absolute;
  top: 50%;
  left: 50%;
  display: flex;
  align-items: center;
  justify-content: center;
  /* A share of the square stage, not `aspect-ratio`: WebKit adds the border to a height worked out
     from the width, and the hub became an oval (WH-03). */
  width: 20%;
  height: 20%;
  padding: 0;
  overflow: hidden;
  border: 6px solid var(--color-surface);
  border-radius: 50%;
  background: var(--color-surface);
  box-shadow: var(--shadow-2);
  color: var(--color-text);
  font-family: var(--font-display);
  font-size: clamp(14px, 2.2vw, 20px);
  font-weight: var(--font-weight-medium);
  transform: translate(-50%, -50%);
  cursor: default;
}

.wheel__hub--text {
  background: var(--color-accent);
  color: var(--color-on-accent);
}

.wheel__hub--ready {
  cursor: pointer;
  transition: box-shadow var(--duration-fast) var(--ease-standard);
}

/* Ready to spin: a ring on hover and keyboard focus instead of a looping pulse. */
.wheel__hub--ready:hover,
.wheel__hub--ready:focus-visible {
  box-shadow:
    var(--shadow-2),
    0 0 0 8px var(--color-accent-soft);
}

.wheel__debug {
  position: absolute;
  bottom: 0;
  left: 0;
  margin: 0;
  padding: var(--space-1) var(--space-2);
  border-radius: var(--radius-xs);
  background: var(--color-inverse-bg);
  color: var(--color-inverse-fg);
  font-size: var(--font-size-xs);
}

.wheel__deciding {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  border-radius: var(--radius-xl);
  background: var(--color-surface);
}

.wheel__skeleton {
  aspect-ratio: 1;
}

.wheel__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-4);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
}

/*
 * A wide window (DT-02, DT-17): the page is one screen. The lists and the wheel's card share what
 * the header and any notices leave, and the wheel takes all of its card. In a very low window the
 * page scrolls instead.
 */
:global(.shell__main:has(> .wheel--wide)) {
  display: flex;
  flex-direction: column;
  min-height: calc(100dvh - 2 * var(--space-5));
}

.wheel--wide {
  flex: 1 1 auto;
}

.wheel--wide .wheel__header {
  flex: none;
}

.wheel--wide .wheel__layout,
.wheel--wide .wheel__deciding {
  flex: 1 1 0;
  min-height: 420px;
}

/* Rows over and under the wheel (below) take their part. */
@media (max-width: 1199px) {
  .wheel--wide .wheel__layout,
  .wheel--wide .wheel__deciding {
    min-height: 540px;
  }
}

.wheel--wide .wheel__layout {
  display: grid;
  grid-template-rows: minmax(0, 1fr);
  grid-template-columns: clamp(300px, 24%, 360px) minmax(0, 1fr);
  gap: var(--space-4);
}

.wheel--wide .wheel__layout:has(> .wheel__side--own) {
  grid-template-columns: clamp(300px, 26%, 440px) minmax(0, 1fr);
}

/* As high as the wheel's card: the list of lots scrolls inside, an own list and its form together. */
.wheel--wide .wheel__side {
  --wheel-list-height: none;
  position: relative;
  contain: size;
}

.wheel--wide .wheel__side:not(.wheel__side--own) > :deep(.slots) {
  flex: 1 1 auto;
}

.wheel--wide .wheel__side > :deep(.off) {
  flex: none;
  max-height: 45%;
}

.wheel--wide .wheel__side--own {
  overflow-y: auto;
  border-radius: var(--radius-lg);
}

.wheel--wide .wheel__side--own > :deep(*) {
  flex: none;
}

.wheel--wide .wheel__stage-card,
.wheel--wide .wheel__deciding {
  --wheel-pad: 22px;
  /* Room above and under the wheel where the corners beside it are too small. */
  --wheel-over: 0px;
  --wheel-under: 0px;
  position: relative;
  container: wheel-card / size;
  padding: var(--wheel-pad);
}

.wheel--wide .wheel__stage,
.wheel--wide .wheel__skeleton {
  flex: none;
  width: min(100cqw, 100cqh - var(--wheel-over) - var(--wheel-under), 1000px) !important;
}

/*
 * The corners of the card. The first one's text runs along the wheel: the float is the square
 * around its upper left quarter (100cqh is the wheel's height).
 */
.wheel__about,
.wheel__line {
  min-width: 0;
}

.wheel--wide .wheel__about,
.wheel--wide .wheel__actions,
.wheel--wide .wheel__notes,
.wheel--wide .wheel__seal {
  position: absolute;
  z-index: var(--z-raised);
}

.wheel--wide .wheel__about {
  top: var(--space-4);
  left: var(--space-5);
  width: calc(50cqw + var(--wheel-pad) - var(--space-5));
  height: 45%;
  overflow: hidden;
  pointer-events: none;
}

.wheel--wide .wheel__about::before {
  float: right;
  width: min(50cqh, 500px);
  height: 100%;
  content: '';
  shape-outside: circle(min(50cqh, 500px) at 100% calc(50cqh + var(--wheel-pad) - var(--space-4)));
  shape-margin: var(--space-4);
}

.wheel__format {
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
}

.wheel__round {
  color: var(--color-text-2);
}

.wheel--wide .wheel__format + .wheel__round + .wheel__line {
  margin-top: var(--space-2);
}

.wheel--wide .wheel__actions {
  top: var(--space-4);
  right: var(--space-4);
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: var(--space-2);
}

.wheel--wide .wheel__notes {
  bottom: var(--space-4);
  left: var(--space-5);
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  max-width: calc(50cqw - 24cqh - 90px);
}

/* "Check this spin" comes over the ticket: beside it, both would reach the wheel. */
.wheel--wide .wheel__seal {
  right: var(--space-5);
  bottom: var(--space-2);
  flex-wrap: wrap-reverse;
  justify-content: flex-end;
  max-width: 280px;
}

.wheel--wide .wheel__seal :deep([data-test='seal-check']) {
  flex: 0 0 100%;
  justify-content: flex-end;
}

/* No room beside the wheel: the corners are rows over and under it. */
@container wheel-card ((aspect-ratio <= 1.12) or (width < 700px)) {
  .wheel--wide .wheel__stage {
    --wheel-over: 56px;
    --wheel-under: 44px;
    margin-block: var(--wheel-over) var(--wheel-under);
  }

  .wheel--wide .wheel__about {
    right: var(--space-5);
    width: auto;
    height: 60px;
  }

  .wheel--wide .wheel__about::before {
    content: none;
  }

  /* The chip and the subtitle say it too. */
  .wheel--wide .wheel__format {
    display: none;
  }

  .wheel--wide .wheel__round {
    line-height: var(--control-height-sm);
    white-space: nowrap;
  }

  .wheel--wide .wheel__format + .wheel__round + .wheel__line {
    margin-top: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .wheel--wide .wheel__actions {
    flex-direction: row-reverse;
  }

  .wheel--wide .wheel__actions :deep(svg) {
    display: none;
  }

  .wheel--wide .wheel__notes {
    gap: 0;
    max-width: 45%;
  }

  .wheel--wide .wheel__notes :deep(p) {
    font-size: var(--font-size-sm);
  }
}

/*
 * Phones and narrow windows (WH-01). `--wheel-bar` is the height of the bar at rest: its two lines
 * of text and its buttons. `svh` is the window with all of the browser's bars: the wheel keeps its
 * size when Safari hides them.
 */
.wheel--compact {
  --wheel-gutter: var(--space-5);
  --wheel-below: 0px;
  --wheel-bar-end: max(var(--space-2-5), env(safe-area-inset-bottom, 0px));
  --wheel-bar: calc(
    var(--space-2) + 36px + var(--space-1-5) + var(--control-height-lg) + var(--wheel-bar-end)
  );
  gap: 0;
}

.wheel--compact .wheel__notices {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.wheel--compact .wheel__notices:not(:empty) {
  margin-bottom: var(--space-2);
}

.wheel--compact .wheel__stage-card {
  gap: 0;
  padding: 0;
  overflow: visible;
  border-radius: 0;
  background: none;
  box-shadow: none;
}

/* 40 px down to the wheel: the text, and under it the pointer's head. */
.wheel--compact .wheel__line {
  height: 26px;
  margin-block: var(--space-1) var(--space-3-5);
}

.wheel--compact .wheel__stage {
  min-width: 0;
}

/* The line stands over the wheel by itself. */
.wheel--compact .wheel__about {
  display: contents;
}

.wheel--compact .wheel__bar {
  position: sticky;
  bottom: var(--wheel-below);
  z-index: var(--z-sticky);
}

/*
 * Tabbing to a control of the lists brings it out from under the bar. Not with the window's
 * scroll-padding: the bar's own buttons would lie in it, and the page would move with each focus.
 */
.wheel--compact .wheel__side :deep(:is(a, button, input, textarea, summary, [tabindex])) {
  scroll-margin-bottom: calc(var(--wheel-bar) + var(--wheel-below) + var(--space-16));
}

:global(html:has(.shell .wheel--compact)) {
  scroll-padding-bottom: 0;
}

.wheel--compact .wheel__side :deep(h2) {
  scroll-margin-top: var(--space-6);
}

.wheel--compact .wheel__deciding {
  padding: 0;
  background: none;
}

.wheel--stack {
  /* As high as the window, so the bar is at its end also under a short page. */
  min-height: calc(100dvh - var(--space-5) - var(--wheel-below));
  /* The turning canvas and the confetti reach past the window. */
  overflow-x: clip;
  margin: 0 calc(-1 * var(--wheel-gutter)) calc(-1 * var(--space-5));
  padding-inline: var(--wheel-gutter);
}

.wheel--stack .wheel__layout {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: var(--space-5);
  margin-bottom: var(--space-4);
}

.wheel--stack .wheel__side {
  flex: none;
  order: 1;
}

/* The empty own list, with no wheel above it. */
.wheel--compact .wheel__side:only-child {
  margin-top: var(--space-3);
}

.wheel--stack .wheel__stage-card {
  flex: none;
}

/* The whole wheel, above the bar and the menu. */
.wheel--stack .wheel__stage,
.wheel--stack .wheel__skeleton {
  width: max(
    180px,
    min(
      100%,
      100svh - var(--wheel-top, 108px) - var(--wheel-bar) - var(--wheel-below) - var(--space-1)
    )
  ) !important;
}

.wheel--stack .wheel__skeleton {
  margin-top: var(--space-10);
}

.wheel--stack .wheel__bar {
  margin: auto calc(-1 * var(--wheel-gutter)) 0;
}

@media (max-width: 640px) {
  .wheel--compact {
    --wheel-gutter: var(--space-3);
    --wheel-below: var(--shell-bar-height, 0px);
    --wheel-bar-end: var(--space-2-5);
  }

  .wheel--stack {
    min-height: calc(100dvh - var(--space-3) - var(--wheel-below));
    margin-bottom: calc(-1 * var(--space-4));
  }
}

/* A phone on its side: the wheel at full height stays on the left, the rest scrolls beside it. */
.wheel--side {
  --wheel-edge: var(--space-3);
  display: grid;
  grid-template-rows: auto auto auto auto minmax(0, 1fr) auto;
  grid-template-columns:
    min(100svh - 2 * var(--wheel-edge) - var(--space-2) - var(--wheel-below), 54%)
    minmax(0, 1fr);
  column-gap: var(--space-4);
  min-height: calc(100dvh - 2 * var(--wheel-edge) - var(--wheel-below));
}

.wheel--side > * {
  grid-column: 2;
}

.wheel--side .wheel__layout,
.wheel--side .wheel__stage-card {
  display: contents;
}

.wheel--side .wheel__stage {
  position: sticky;
  top: calc(var(--wheel-edge) + var(--space-2));
  grid-row: 1 / -1;
  grid-column: 1;
  align-self: start;
  width: 100%;
  margin-top: var(--space-2);
}

.wheel--side .wheel__line,
.wheel--side .wheel__side {
  grid-column: 2;
}

.wheel--side .wheel__deciding {
  grid-row: 1 / -1;
  grid-column: 1;
}

.wheel--side .wheel__line {
  grid-row: 4;
  margin-bottom: var(--space-1);
}

.wheel--side .wheel__side {
  grid-row: 5;
}

.wheel--side .wheel__bar {
  grid-row: 6;
}

.wheel--side .wheel__bar:not(.bar--result) {
  --wheel-gutter: 0px;
}
</style>
