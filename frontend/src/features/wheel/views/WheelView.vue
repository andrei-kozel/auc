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
} from '@/shared/ui'
import { getRealtimeClient } from '@/shared/api/ws'
import type { OwnGameStart, OwnSpinResult, Seal, Spin, WheelSlot } from '@/shared/api/contract'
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
import { useWheelOptions } from '../useWheelOptions'
import { useSpinPlayback, type PlaybackFrame } from '../useSpinPlayback'
import WheelCanvas from '../components/WheelCanvas.vue'
import WheelPointer from '../components/WheelPointer.vue'
import WheelEffects from '../components/WheelEffects.vue'
import WheelSlotList from '../components/WheelSlotList.vue'
import SpinButton from '../components/SpinButton.vue'
import WinnerReveal from '../components/WinnerReveal.vue'
import ConfirmWinnerDialog from '../components/ConfirmWinnerDialog.vue'
import SpinSettingsDialog from '../components/SpinSettingsDialog.vue'
import CenterImage from '../components/CenterImage.vue'
import OwnListEditor from '../components/OwnListEditor.vue'
import FormatPicker from '../components/FormatPicker.vue'
import GamePanel from '../components/GamePanel.vue'
import OffWheelList from '../components/OffWheelList.vue'
import SealPanel from '../components/SealPanel.vue'

/**
 * /wheel (M2-01…M2-05, design "3 · Wheel"). Two sources: the live auction's lots (spins are
 * auction events; the winner can be confirmed, which ends the auction) and the streamer's own
 * list (spins never touch an auction). The server draws every spin; this page only plays it on
 * the server clock. The result opens as a dialog over the wheel; spin settings open as a
 * dialog from the toolbar.
 *
 * Wheel games (M7-01, M7-02) are played on either wheel, one spin per round: while a round turns
 * everything here shows the game as it was before it (`useWheelGame`), and the result dialog
 * opens after the last round only. Verifiable random (M7-03) adds the fingerprint under the
 * auction wheel.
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
const hub = ref<HTMLButtonElement>()
const debugEl = ref<HTMLElement>()
const announcement = ref('')
let lastRotation = 0

let lastDebug = ''

function onFrame(frame: PlaybackFrame) {
  lastRotation = frame.rotation
  canvas.value?.setRotation(frame.rotation)
  pointer.value?.follow(frame.rotation)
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
}

function onReveal(spin: Spin) {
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
const wheelOptions = useWheelOptions(() =>
  toast.show({ message: t('wheelGame.saveFailed'), tone: 'danger' }),
)
const options = wheelOptions.options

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
  void nextTick(() => document.querySelector<HTMLElement>('[data-test="wheel-spin"]')?.focus())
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
/** The result dialog; closing it keeps the result on the page (reopen from the toolbar). */
const resultOpen = ref(false)
const settle = useSettleStore()
/** The result waits behind the settle dialog, to open when it closes. */
let resultAfterSettle = false
watch(revealed, (now) => {
  if (now) return
  resultOpen.value = false
  stopCelebrating()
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

// ── why the wheel cannot spin ──
const timerRunning = computed(() => auction.timer?.state === 'running')
const waiting = computed(() => auction.pending.length)
const blockedReason = computed<string | undefined>(() => {
  if (isAuction.value) {
    if (auction.phase === 'ended') return t('wheel.reasons.ended')
    if (auction.phase !== 'live') return t('wheel.reasons.loading')
    if (timerRunning.value) return t('wheel.reasons.timerRunning')
    // Bids that come in during a game wait; its rounds go on.
    if (wheelGame.playable.value) return undefined
    if (waiting.value > 0 && revealed.value?.game && !stale.value)
      return t('wheelGame.waitingAfter', { n: fmt.num(waiting.value) }, waiting.value)
    if (waiting.value > 0)
      return t('wheel.reasons.queue', { n: fmt.num(waiting.value) }, waiting.value)
    if (spinning.value) return undefined
    if (onWheel.value.length === 0) return t('wheel.reasons.empty')
    if (needsTwo.value && onWheel.value.length < 2) return t('wheelGame.needsTwo')
    return undefined
  }
  // The own list's own words (M3 review L20): no auction is involved here.
  if (own.phase === 'error') return t('wheel.reasons.ownFailed')
  if (own.phase !== 'ready') return t('wheel.reasons.ownLoading')
  if (wheelGame.playable.value) return undefined
  if (own.items.length === 0) return t('wheel.reasons.ownEmpty')
  if (needsTwo.value && own.items.length < 2) return t('wheelGame.needsTwoOwn')
  return undefined
})
/** The next press starts a game (or starts a stopped one again). */
const needsTwo = computed(() => gameStale.value || options.value.format !== 'normal')
const sending = wheelGame.busy
/** The format of the next spin cannot be changed now. */
const choiceLocked = computed(
  () => spinning.value || sending.value || (isAuction.value && !auctionLive.value),
)

/** The one main action: the next round, a new game, or a normal spin. */
async function spin() {
  if (!canSpin.value) return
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

/** Toolbar chip: "12 s" or "8–16 s", plus "×2" when dividing. */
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
const settingsOpen = ref(false)

async function openSettings() {
  // The dialog edits all wheel settings: a format picked a moment ago belongs to them.
  await wheelOptions.save()
  settingsOpen.value = true
}

// ── verifiable random (auction wheel) ──
/** The seal of what is on now, else of the next spin. */
const seal = computed<{ seal: Seal | null; of: 'spin' | 'game' | 'next' } | undefined>(() => {
  if (!isAuction.value) return undefined
  const used = gameRunning.value
    ? game.value?.seal
    : spinning.value
      ? activeSpin.value?.seal
      : undefined
  if (used) return { seal: used, of: gameRunning.value ? 'game' : 'spin' }
  // This game or spin was drawn without one.
  if (gameRunning.value || spinning.value || !auctionLive.value) return undefined
  return auction.seal || verifiable.value ? { seal: auction.seal, of: 'next' } : undefined
})
const checkedSeal = computed(() => (isAuction.value ? revealed.value?.seal : undefined))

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

// ── confirm ──
const confirmOpen = ref(false)

// A newer spin replaces the one being confirmed: close the dialog for good (it must never
// reopen for the next result) and put focus back on the Spin button.
watch(
  () => revealed.value?.spin.id,
  async () => {
    if (!confirmOpen.value) return
    confirmOpen.value = false
    await nextTick()
    document.querySelector<HTMLElement>('[data-test="wheel-spin"]')?.focus()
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
    <div class="wheel">
      <ConnectionBanner :status="auction.connection" @retry="retryConnection" />
      <SettingsFailedNotice />

      <header class="wheel__header">
        <RouterLink to="/" class="wheel__back" :aria-label="t('wheel.backToBoard')">
          <AIcon name="chevron-left" :size="18" />
        </RouterLink>
        <div class="wheel__title">
          <h1 class="a-text-h1" data-testid="truncation-check">{{ t('wheel.title') }}</h1>
          <p v-if="!deciding" class="wheel__subtitle a-num" data-test="wheel-subtitle">
            {{ subtitle }}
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
            :aria-label="t('wheel.settingsOpen', { value: durationChip })"
            data-test="wheel-settings-open"
            @click="openSettings"
          >
            <AIcon name="sliders" :size="16" />
            {{ durationChip }}
          </button>
          <!-- Always in its place, also without a result: coming and going would move the wheel. -->
          <AButton
            variant="secondary"
            icon-start="trophy"
            :disabled="!revealed || settling"
            data-test="wheel-show-result"
            @click="resultOpen = true"
          >
            <span class="wheel__result-label">{{ t('wheel.showResult') }}</span>
          </AButton>
          <SpinButton
            :label="spinLabel"
            :blocked="!!blockedReason || settling"
            :describedby="blockedReason ? reasonId : undefined"
            :busy="sending || spinning"
            @spin="spin"
          />
        </div>
      </header>

      <ABanner
        v-if="source === 'auction' && auction.phase === 'none'"
        tone="info"
        data-test="wheel-no-auction"
      >
        {{ t('wheel.noLive') }}
      </ABanner>
      <ABanner
        v-if="isAuction && auction.phase === 'ended'"
        tone="info"
        icon="flag"
        data-test="wheel-ended"
      >
        {{ t('wheel.ended') }}
        <template #actions>
          <AButton v-if="auction.current" variant="secondary" size="sm" @click="openHistory">
            {{ t('wheel.openHistory') }}
          </AButton>
        </template>
      </ABanner>
      <ABanner v-if="!isAuction && own.phase === 'error'" tone="danger">
        {{ t('wheel.loadFailed') }}
        <template #actions>
          <AButton variant="secondary" size="sm" @click="reloadOwn">{{
            t('common.retry')
          }}</AButton>
        </template>
      </ABanner>
      <div
        v-if="blockedReason && !deciding && !(isAuction && auction.phase === 'ended')"
        :id="reasonId"
        class="wheel__reason"
        data-test="wheel-spin-reason"
      >
        <AIcon name="alert-triangle" :size="16" />
        <p>{{ blockedReason }}</p>
        <template v-if="isAuction && auctionLive && (timerRunning || waiting > 0)">
          <AButton
            v-if="timerRunning"
            size="sm"
            variant="secondary"
            icon-start="pause"
            :loading="pauseCommand.busy.value"
            data-test="wheel-pause-timer"
            @click="pauseTimer"
          >
            {{ t('wheel.pauseTimer') }}
          </AButton>
          <AButton
            v-else
            size="sm"
            variant="secondary"
            data-test="wheel-go-queue"
            @click="goToQueue"
          >
            {{ t('wheel.goToQueue') }}
          </AButton>
        </template>
      </div>
      <!-- The ended banner already says why; keep the id for aria-describedby. -->
      <span
        v-else-if="blockedReason && !deciding"
        :id="reasonId"
        class="a-visually-hidden"
        data-test="wheel-spin-reason"
        >{{ blockedReason }}</span
      >

      <section
        v-if="deciding"
        class="wheel__deciding"
        aria-busy="true"
        :aria-label="t('wheel.loading')"
        data-test="wheel-loading"
      >
        <ASkeleton shape="circle" width="min(600px, 100%)" height="auto" class="wheel__skeleton" />
        <ASkeleton shape="block" height="52px" width="200px" />
      </section>
      <div v-else class="wheel__layout">
        <aside class="wheel__side" :class="{ 'wheel__side--own': !isAuction }">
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

        <section class="wheel__stage-card" :aria-label="t('wheel.title')">
          <GamePanel
            v-if="game || (isAuction ? auctionLive : own.phase === 'ready')"
            :options="options"
            :game="game"
            :over="!!game && !gameRunning"
            :stale="gameStale"
            :result="roundText"
            :waiting="isAuction ? waiting : 0"
            :auto="wheelGame.auto.value"
            :own="!isAuction"
            :locked="choiceLocked"
            :giving-up="cancelling"
            @change="wheelOptions.change"
            @toggle-auto="wheelGame.toggleAuto"
            @give-up="giveUp"
            @show-all="showAll"
          />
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
                'wheel__hub--ready': canSpin,
                'wheel__hub--text': wheelSettings.centerImage.kind === 'none',
              }"
              :aria-label="spinLabel"
              :aria-disabled="canSpin ? undefined : 'true'"
              :aria-describedby="blockedReason ? reasonId : undefined"
              data-test="wheel-hub"
              @click="spin"
            >
              <span v-if="wheelSettings.centerImage.kind === 'none'" aria-hidden="true">
                {{ spinning ? '' : t('wheel.hubLabel') }}
              </span>
              <CenterImage v-else :image="wheelSettings.centerImage" />
            </button>
            <WheelEffects ref="effects" :reduced="reduced" />
            <p
              v-if="reduced && spinning"
              class="wheel__countdown a-num"
              data-test="wheel-countdown"
            >
              {{ t('wheel.resultIn', { n: fmt.num(playback.secondsLeft.value) }) }}
            </p>
            <pre
              v-if="debug"
              ref="debugEl"
              class="wheel__debug"
              aria-hidden="true"
              data-test="wheel-debug"
            />
          </div>
          <!-- Under the wheel: above it, the last round's stop would push the wheel down. -->
          <FormatPicker
            v-if="game && !gameRunning"
            :options="options"
            :locked="choiceLocked"
            @change="wheelOptions.change"
          />
          <SealPanel
            v-if="seal || checkedSeal"
            :seal="seal?.seal"
            :of="seal?.of ?? 'next'"
            :checked="checkedSeal"
          />
        </section>
      </div>

      <div class="a-visually-hidden" aria-live="polite" data-test="wheel-announcer">
        {{ announcement }}
      </div>

      <WinnerReveal
        v-if="revealed"
        v-model:open="resultOpen"
        :source="isAuction ? 'auction' : 'own'"
        :name="revealed.name"
        :weight="revealed.weight"
        :total="revealed.total"
        :at-or-below="revealed.atOrBelow"
        :seq="isAuction ? revealed.spin.seq : undefined"
        :duration-ms="revealed.spin.durationMs"
        :hidden="hideAmounts"
        :can-confirm="
          isAuction && auctionLive && revealed.current && !(revealed.game && waiting > 0)
        "
        :stale="stale"
        :ended="isAuction && confirmedSpin"
        :respin-blocked="!!blockedReason"
        :respin-busy="sending"
        :respin-label="options.format === 'normal' ? undefined : t('wheelGame.playAgain')"
        :game="revealed.game"
        :waiting="isAuction && revealed.game ? waiting : 0"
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
      <SpinSettingsDialog v-model:open="settingsOpen" />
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

/* One line: a long winner name would push the wheel down (the result shows it in full). */
.wheel__subtitle {
  overflow: hidden;
  color: var(--color-text-2);
  text-overflow: ellipsis;
  white-space: nowrap;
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

.wheel__reason {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-3);
  padding: var(--space-2-5) var(--space-4);
  border-radius: var(--radius-banner);
  background: var(--color-warning-soft);
  color: var(--color-text);
  font-size: var(--font-size-md);
}

.wheel__reason p {
  flex: 1 1 240px;
}

.wheel__layout {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: var(--space-4);
}

.wheel__side {
  display: flex;
  flex: 1 1 300px;
  flex-direction: column;
  gap: var(--space-4);
  min-width: 0;
  max-width: 360px;
}

.wheel__side--own {
  max-width: 440px;
}

.wheel__stage-card {
  display: flex;
  flex: 999 1 520px;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-5);
  min-width: 0;
  padding: var(--space-6);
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
  /* All of it in the window, whatever stands above it (useStageTop), down to a size that still
     shows the names. */
  width: min(100%, 860px, max(420px, calc(100dvh - var(--wheel-top, 236px) - var(--space-6))));
  min-width: min(100%, 280px);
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

.wheel__countdown {
  position: absolute;
  bottom: 8%;
  left: 50%;
  padding: var(--space-1) var(--space-4);
  border-radius: var(--radius-pill);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
  font-family: var(--font-display);
  font-size: var(--font-size-5xl);
  font-weight: var(--font-weight-medium);
  transform: translateX(-50%);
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
  gap: var(--space-5);
  padding: var(--space-6);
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

/* Narrow screens: the wheel first, the list under it. */
@media (width < 900px) {
  /* Two lines, also when one is enough: a result must not push the wheel down. */
  .wheel__subtitle {
    display: -webkit-box;
    min-height: 2lh;
    white-space: normal;
    overflow-wrap: anywhere;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 2;
    line-clamp: 2;
  }

  .wheel__side {
    order: 1;
    max-width: none;
  }

  .wheel__stage-card {
    padding: var(--space-4);
  }

  /* One column: the page scrolls anyway, and the wheel takes the width. */
  .wheel__stage {
    width: min(100%, calc(100dvh - 200px));
  }
}

/* Phones: the controls take a row of their own, with Spin on the space left. */
@media (max-width: 640px) {
  .wheel__toolbar {
    flex: 1 1 100%;
    flex-wrap: nowrap;
  }

  .wheel__toolbar > * {
    padding-inline: var(--space-2-5);
  }

  .wheel__toolbar > :deep(*) {
    min-width: var(--touch-target-min);
  }

  .wheel__toolbar > :deep(.spin-button) {
    flex: 1 1 auto;
    min-width: 0;
    padding-inline: var(--space-2);
  }
}

/* The smallest phones: the cup alone, so that Spin stays in the row. Its name is still read out. */
@media (max-width: 359px) {
  .wheel__result-label {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }
}
</style>
