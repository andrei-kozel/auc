/**
 * The wheel game of the page's wheel (M7, m7-wheels-design §3, §5): its state as it may be shown
 * now, starting, playing round by round and giving up, on the auction wheel and the own list.
 *
 * A round's result is known here as soon as it is drawn. `game` therefore stays as it was before
 * the round until that spin has come to rest in this tab, also after a refresh, in a tab opened
 * mid-spin and with reduced motion.
 *
 * Rounds that play by themselves are asked for by one tab only: the one that started the game
 * (remembered for a refresh). Two tabs asking at once is harmless: the server draws one round
 * and answers the other `spin_in_progress`.
 */
import { computed, onBeforeUnmount, onMounted, ref, watch, type Ref } from 'vue'
import { getRealtimeClient } from '@/shared/api/ws'
import {
  CodeGameRunning,
  CodeSpinInProgress,
  CodeSpinStale,
  type GameFormat,
  type OwnGameStart,
  type OwnSpinResult,
  type Spin,
  type WheelGame,
} from '@/shared/api/contract'
import { useAuctionStore } from '@/features/auction/store'
import { useSettingsStore } from '@/features/settings/store'
import { useOwnWheelStore } from './store'
import { spinEndsAt } from './geometry'
import { beforeRound, isOver, isRoundOf } from './game'
import { isRefused, type Refused, type useWheelCommand } from './useWheelCommand'

/** From the end of a round to the next one, when rounds play by themselves. */
export const NextRoundMs = 2500
/** How long the game of an accepted `wheel.start` may take to arrive over the socket. */
const ArrivalMs = 5000
/** At least this long after the page can go on (a refresh long after the round). */
const minWaitMs = 1000

const storageKey = 'auc.wheelGame'

function readAuto(): string | undefined {
  try {
    return window.sessionStorage.getItem(storageKey) ?? undefined
  } catch {
    return undefined
  }
}

function writeAuto(id: string | undefined) {
  try {
    if (id) window.sessionStorage.setItem(storageKey, id)
    else window.sessionStorage.removeItem(storageKey)
  } catch {
    /* storage blocked: a refresh stops the rounds, the button starts them again */
  }
}

/** Another tab was faster, which is as good. */
const raceCodes = [CodeSpinInProgress, CodeGameRunning]

export interface WheelGameOptions {
  isAuction: Readonly<Ref<boolean>>
  /** The spin that has come to rest in this tab (useSpinPlayback). */
  restedId: Readonly<Ref<string | undefined>>
  /** Rounds cannot be spun now (the timer runs, the socket is down…). */
  blocked: () => boolean
  send: ReturnType<typeof useWheelCommand>['send']
  sending: Readonly<Ref<boolean>>
  /** Spins the own list; shows its own errors except the quiet ones. */
  spinOwn: (
    options: { start?: OwnGameStart; game?: string },
    quiet: readonly string[],
  ) => Promise<OwnSpinResult | Refused | 'failed'>
  cancelOwn: () => Promise<boolean>
}

export function useWheelGame(o: WheelGameOptions) {
  const auction = useAuctionStore()
  const own = useOwnWheelStore()
  const settings = useSettingsStore()

  /** After its latest round: only for decisions that show nothing. */
  const latest = computed<WheelGame | null>(() => (o.isAuction.value ? auction.game : own.game))
  const spin = computed<Spin | null>(() => (o.isAuction.value ? auction.spin : own.spin))
  /** The latest round's wheel has not come to rest here. */
  const turning = computed(
    () =>
      !!latest.value && isRoundOf(latest.value, spin.value) && o.restedId.value !== spin.value?.id,
  )
  const game = computed<WheelGame | null>(() =>
    latest.value && spin.value && turning.value
      ? beforeRound(latest.value, spin.value)
      : latest.value,
  )
  const over = computed(() => !!game.value && isOver(game.value))
  const running = computed(() => !!game.value && !over.value)
  /** False: the lots changed under the game. Unsaved edits of the own list count already. */
  const current = computed(() => !!latest.value?.current && (o.isAuction.value || !own.dirty))
  const playable = computed(() => running.value && current.value)

  // ── rounds by themselves ──
  const autoId = ref(readAuto())
  const auto = computed(() => !!latest.value && autoId.value === latest.value.id)

  function setAuto(id: string | undefined) {
    autoId.value = id
    writeAuto(id)
  }

  function toggleAuto() {
    setAuto(auto.value ? undefined : latest.value?.id)
  }

  function claim(game: WheelGame) {
    setAuto(settings.settings.wheel.autoNext ? game.id : undefined)
  }

  let left = false
  onBeforeUnmount(() => (left = true))

  /** The auction's game once the live state includes event `seq`; null when it does not come. */
  function gameAt(seq: number): Promise<WheelGame | null> {
    const here = () => (auction.live?.seq ?? 0) >= seq
    if (here()) return Promise.resolve(auction.game)
    return new Promise((resolve) => {
      const finish = (game: WheelGame | null) => {
        clearTimeout(timeout)
        stop()
        resolve(game)
      }
      const timeout = setTimeout(() => finish(null), ArrivalMs)
      const stop = watch(here, (now) => now && finish(auction.game))
    })
  }

  /** Starting is two commands on the auction wheel: busy for both. */
  const starting = ref(false)
  const busy = computed(() => starting.value || o.sending.value)

  async function start(format: GameFormat, group: number, show: number) {
    if (busy.value) return
    const options: OwnGameStart = { format, group, show }
    if (!o.isAuction.value) {
      const result = await o.spinOwn({ start: options }, raceCodes)
      if (result !== 'failed' && !isRefused(result) && result.game) claim(result.game)
      return
    }
    starting.value = true
    try {
      const started = await o.send('wheel.start', options, raceCodes)
      if (started === 'failed' || isRefused(started)) return
      // The first round names its game, like every other. If the game does not arrive, the
      // button plays the round once it does.
      const game = await gameAt(started.seq)
      if (!game || left) return
      claim(game)
      await o.send('wheel.spin', { game: game.id }, [...raceCodes, CodeSpinStale])
    } finally {
      starting.value = false
    }
  }

  /**
   * Plays the next round of this very game: when it ended or was given up meanwhile, the server
   * says `spin_stale` and nothing is spun. The live state shows why, so nobody is told, but the
   * rounds stop playing by themselves; as they do after a failure, which was explained.
   */
  async function next() {
    if (busy.value || turning.value || !playable.value || !latest.value) return
    const game = latest.value.id
    const quiet = [...raceCodes, CodeSpinStale]
    const result = o.isAuction.value
      ? await o.send('wheel.spin', { game }, quiet)
      : await o.spinOwn({ game }, quiet)
    const stopped = result === 'failed' || (isRefused(result) && result.refused === CodeSpinStale)
    if (stopped && autoId.value === game) setAuto(undefined)
  }

  async function giveUp(): Promise<boolean> {
    if (!latest.value) return true
    if (!o.isAuction.value) return o.cancelOwn()
    return (await o.send('wheel.cancel', {})) !== 'failed'
  }

  const mounted = ref(false)
  onMounted(() => (mounted.value = true))
  let timer: ReturnType<typeof setTimeout> | undefined
  const ready = computed(
    () =>
      mounted.value &&
      auto.value &&
      playable.value &&
      !turning.value &&
      !busy.value &&
      // The first round belongs to starting the game.
      (latest.value?.round ?? 0) > 0 &&
      !o.blocked(),
  )
  watch(
    [ready, () => latest.value?.id, () => latest.value?.round],
    () => {
      clearTimeout(timer)
      timer = undefined
      if (!ready.value || !spin.value) return
      const wait = spinEndsAt(spin.value) + NextRoundMs - getRealtimeClient().serverNow()
      timer = setTimeout(() => ready.value && void next(), Math.max(minWaitMs, wait))
    },
    { immediate: true },
  )
  onBeforeUnmount(() => clearTimeout(timer))

  return {
    game,
    turning,
    over,
    running,
    current,
    playable,
    auto,
    toggleAuto,
    busy,
    start,
    next,
    giveUp,
  }
}
