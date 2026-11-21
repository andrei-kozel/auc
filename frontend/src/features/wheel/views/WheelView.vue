<script setup lang="ts">
import SettingsFailedNotice from '@/features/settings/components/SettingsFailedNotice.vue'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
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
import type { Spin } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import AppShell from '@/features/shell/AppShell.vue'
import ConnectionBanner from '@/features/auction/components/ConnectionBanner.vue'
import { useAuctionStore } from '@/features/auction/store'
import { useCommand } from '@/features/auction/useCommand'
import { commandErrorMessage } from '@/features/auction/commandErrors'
import { useSettingsStore } from '@/features/settings/store'
import { OwnWheelSaveError, useOwnWheelStore } from '../store'
import { isApiError } from '@/shared/api/http'
import { CodeConflict } from '@/shared/api/generated/dto'
import { CodeSpinStale } from '@/shared/api/contract'
import { itemsModel, lotsModel, spinModel, type WheelModel } from '../model'
import { useSpinPlayback, type PlaybackFrame } from '../useSpinPlayback'
import WheelCanvas from '../components/WheelCanvas.vue'
import WheelSlotList from '../components/WheelSlotList.vue'
import SpinButton from '../components/SpinButton.vue'
import WinnerReveal from '../components/WinnerReveal.vue'
import ConfirmWinnerDialog from '../components/ConfirmWinnerDialog.vue'
import CenterImage from '../components/CenterImage.vue'
import OwnListEditor from '../components/OwnListEditor.vue'

/**
 * /wheel (M2-01…M2-05, design "3 · Wheel" and "3b · Winner reveal"). Two sources: the live
 * auction's lots (spins are auction events; the winner can be confirmed, which ends the
 * auction) and the streamer's own list (spins never touch an auction). The server draws every
 * spin; this page only plays it on the server clock.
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
const spinCommand = useCommand()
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
const activeSpin = computed<Spin | null>(() => (isAuction.value ? auction.spin : own.spin))

const canvas = ref<InstanceType<typeof WheelCanvas>>()
const debugEl = ref<HTMLElement>()
const announcement = ref('')
let lastRotation = 0

function onFrame(frame: PlaybackFrame) {
  lastRotation = frame.rotation
  canvas.value?.setRotation(frame.rotation)
  const el = debugEl.value
  if (el)
    el.textContent = `p ${frame.p.toFixed(4)}  rotation ${frame.rotation.toFixed(3)}°  serverNow−startAt ${Math.round(frame.elapsedMs)} ms`
}

async function onReveal(spin: Spin) {
  // Announce exactly what the result card shows: an own spin whose list changed meanwhile
  // shows no card, so it is not announced either.
  if (!isAuction.value && !own.spinCurrent) return
  const name = winnerNameOf(spin)
  announcement.value = ''
  await nextTick()
  announcement.value = t('wheel.announce', { name: name || '—' })
}

const playback = useSpinPlayback(activeSpin, { onFrame, onReveal, reducedMotion: reduced })
watch(canvas, (el) => el?.setRotation(lastRotation))
const spinning = computed(() => playback.phase.value === 'spinning')

function winnerNameOf(spin: Spin): string {
  const slot = spin.slots[spin.winnerIndex]
  if (!slot) return ''
  if (slot.key) return auction.lotById(slot.key)?.name ?? ''
  return slot.name ?? ''
}

// ── what the wheel shows ──
/** The auction ended by confirming this spin. */
const confirmedSpin = computed(() => {
  const winner = auction.meta?.winner
  const spin = auction.spin
  return !!spin && winner?.method === 'wheel' && winner.spinSeq === spin.seq
})
const showSpinLayout = computed(() => {
  const spin = activeSpin.value
  if (!spin) return false
  if (spinning.value) return true
  return isAuction.value ? spin.current || confirmedSpin.value : own.spinCurrent
})
const model = computed<WheelModel>(() => {
  const spin = activeSpin.value
  if (spin && showSpinLayout.value)
    return spinModel(spin, isAuction.value ? auction.lotById : undefined)
  const dividing = wheelSettings.value.dividing
  return isAuction.value
    ? lotsModel(auction.orderedLots, dividing)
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
  if (!spin || playback.phase.value !== 'done') return null
  if (!isAuction.value && !own.spinCurrent) return null
  const slot = spin.slots[spin.winnerIndex]
  return {
    spin,
    name: winnerNameOf(spin),
    weight: slot?.weight ?? 0,
  }
})
const winnerSlot = computed(() =>
  revealed.value && showSpinLayout.value ? revealed.value.spin.winnerIndex : undefined,
)
const auctionLive = computed(() => auction.phase === 'live')
const stale = computed(
  () => isAuction.value && auctionLive.value && !!revealed.value && !revealed.value.spin.current,
)

// ── why the wheel cannot spin ──
const timerRunning = computed(() => auction.timer?.state === 'running')
const waiting = computed(() => auction.pending.length)
const blockedReason = computed<string | undefined>(() => {
  if (isAuction.value) {
    if (auction.phase === 'ended') return t('wheel.reasons.ended')
    if (auction.phase !== 'live') return t('wheel.reasons.loading')
    if (timerRunning.value) return t('wheel.reasons.timerRunning')
    if (waiting.value > 0)
      return t('wheel.reasons.queue', { n: fmt.num(waiting.value) }, waiting.value)
    if (spinning.value) return undefined
    if (!auction.orderedLots.some((lot) => lot.effective > 0)) return t('wheel.reasons.empty')
    return undefined
  }
  if (own.phase !== 'ready') return t('wheel.reasons.loading')
  if (own.items.length === 0) return t('wheel.reasons.ownEmpty')
  return undefined
})
const sending = computed(() => (isAuction.value ? spinCommand.busy.value : own.spinning))

async function spin() {
  if (blockedReason.value || spinning.value || sending.value) return
  if (isAuction.value) {
    await spinCommand.run('wheel.spin', {})
    return
  }
  let retrying: number | undefined
  try {
    await own.spinList({
      onRetry: () => {
        retrying ??= toast.show({ message: t('commandErrors.retrying'), duration: 0 })
      },
    })
  } catch (error) {
    // Pending edits that could not be saved were already explained by the store's notice.
    if (error instanceof OwnWheelSaveError) return
    toast.show({ message: ownSpinErrorMessage(error), tone: 'danger' })
  } finally {
    if (retrying !== undefined) toast.dismiss(retrying)
  }
}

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

const durationText = computed(() => {
  const duration = wheelSettings.value.duration
  const text =
    duration.mode === 'random'
      ? t('wheel.durationRandom', {
          min: fmt.num(duration.minMs / 1000),
          max: fmt.num(duration.maxMs / 1000),
        })
      : t('wheel.durationFixed', { seconds: fmt.num(duration.fixedMs / 1000) })
  const dividing = wheelSettings.value.dividing
  return dividing > 1 ? `${text} ${t('wheel.dividing', { n: dividing })}` : text
})

const subtitle = computed(() =>
  isAuction.value
    ? t('wheel.subtitleAuction', {
        name: auction.meta?.name ?? '',
        lots: fmt.count('lots', model.value.slots.length),
      })
    : t('wheel.subtitleOwn', { items: fmt.count('items', own.items.length) }),
)

// ── confirm ──
const confirmOpen = ref(false)
const stageCard = ref<HTMLElement>()

// A newer spin replaces the one being confirmed: close the dialog for good (it must never
// reopen for the next result) and put focus back on the Spin button.
watch(
  () => revealed.value?.spin.id,
  async () => {
    if (!confirmOpen.value) return
    confirmOpen.value = false
    await nextTick()
    stageCard.value?.querySelector<HTMLElement>('[data-test="wheel-spin"]')?.focus()
  },
)

// Confirmed: the Confirm button is gone, so focus moves to the result's heading (unless the
// user is already elsewhere, e.g. another tab confirmed).
watch(confirmedSpin, async (now, before) => {
  if (!now || before) return
  await nextTick()
  const active = document.activeElement
  if (active && active !== document.body && !stageCard.value?.contains(active)) return
  document.getElementById('wheel-winner-name')?.focus()
})

// ── lifecycle ──
watch(
  () => own.notice,
  (notice) => {
    if (!notice) return
    if (notice.kind === 'conflict')
      toast.show({ message: t('ownList.conflict'), tone: 'danger', duration: 10000 })
    else if (notice.kind === 'tooBig')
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
  reloadOwn()
})

onBeforeUnmount(() => {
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
          <h1 class="a-text-h1">{{ t('wheel.title') }}</h1>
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
          <AButton
            v-if="auction.current"
            variant="secondary"
            size="sm"
            @click="router.push(`/history/${auction.current.id}`)"
          >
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
        <section ref="stageCard" class="wheel__stage-card" :aria-label="t('wheel.title')">
          <div class="wheel__stage">
            <WheelCanvas ref="canvas" :model="model" :label="wheelLabel" missing-name="—" />
            <span class="wheel__pointer" aria-hidden="true" />
            <span class="wheel__hub" aria-hidden="true">
              <CenterImage :image="wheelSettings.centerImage" />
            </span>
            <pre
              v-if="debug"
              ref="debugEl"
              class="wheel__debug"
              aria-hidden="true"
              data-test="wheel-debug"
            />
          </div>

          <p v-if="reduced && spinning" class="wheel__countdown a-num" data-test="wheel-countdown">
            {{ t('wheel.resultIn', { n: fmt.num(playback.secondsLeft.value) }) }}
          </p>

          <SpinButton
            :label="spinning ? t('wheel.spinning') : t('wheel.spin')"
            :reason="blockedReason"
            :busy="sending || spinning"
            @spin="spin"
          >
            <template v-if="isAuction && auctionLive && (timerRunning || waiting > 0)" #actions>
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
          </SpinButton>
          <p class="wheel__hint">
            {{ durationText }}
            <RouterLink to="/settings#wheel" class="wheel__link">{{
              t('wheel.settingsLink')
            }}</RouterLink>
          </p>

          <WinnerReveal
            v-if="revealed"
            :source="isAuction ? 'auction' : 'own'"
            :name="revealed.name"
            :weight="revealed.weight"
            :total="revealed.spin.total"
            :at-or-below="revealed.spin.atOrBelow"
            :hidden="hideAmounts"
            :can-confirm="isAuction && auctionLive && revealed.spin.current"
            :stale="stale"
            :ended="isAuction && confirmedSpin"
            :respin-blocked="!!blockedReason"
            :respin-busy="sending"
            @respin="spin"
            @confirm="confirmOpen = true"
          />
        </section>

        <div class="wheel__side">
          <section
            v-if="!isAuction && own.phase === 'loading'"
            class="wheel__loading"
            aria-busy="true"
            :aria-label="t('wheel.loading')"
          >
            <ASkeleton v-for="n in 4" :key="n" shape="block" height="34px" />
          </section>
          <OwnListEditor v-if="!isAuction && own.phase === 'ready'" :locked="spinning" />
          <WheelSlotList :model="model" :hidden="hideAmounts" :winner="winnerSlot" />
        </div>
      </div>

      <div class="a-visually-hidden" aria-live="polite" data-test="wheel-announcer">
        {{ announcement }}
      </div>

      <ConfirmWinnerDialog
        v-if="revealed && isAuction"
        v-model:open="confirmOpen"
        :spin="revealed.spin"
        :name="revealed.name"
        :hidden="hideAmounts"
        @respin="spin"
        @go-to-queue="goToQueue"
      />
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
  gap: var(--space-4);
  padding: var(--space-1) var(--space-1) 0;
}

.wheel__back {
  display: flex;
  align-items: center;
  justify-content: center;
  width: var(--control-height-md);
  height: var(--control-height-md);
  border-radius: var(--radius-pill);
  background: var(--color-surface);
  color: var(--color-text);
}

.wheel__title {
  flex: 1 1 260px;
  min-width: 0;
}

.wheel__subtitle,
.wheel__hint {
  color: var(--color-text-2);
}

.wheel__hint {
  font-size: var(--font-size-md);
  text-align: center;
}

.wheel__link {
  margin-left: var(--space-1);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-semibold);
}

.wheel__layout {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: var(--space-4);
}

.wheel__stage-card {
  display: flex;
  flex: 999 1 560px;
  flex-direction: column;
  align-items: center;
  gap: var(--space-5);
  min-width: 0;
  padding: var(--space-6);
  border-radius: var(--radius-xl);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.wheel__stage {
  position: relative;
  width: 100%;
  max-width: 600px;
}

.wheel__pointer {
  position: absolute;
  top: calc(-1 * var(--space-1));
  left: 50%;
  width: 0;
  height: 0;
  border-top: 32px solid var(--color-text);
  border-right: 18px solid transparent;
  border-left: 18px solid transparent;
  transform: translateX(-50%);
}

.wheel__hub {
  position: absolute;
  top: 50%;
  left: 50%;
  width: 23%;
  aspect-ratio: 1;
  border: 6px solid var(--color-border);
  border-radius: 50%;
  background: var(--color-surface);
  transform: translate(-50%, -50%);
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

.wheel__countdown {
  font-family: var(--font-display);
  font-size: var(--font-size-5xl);
  font-weight: var(--font-weight-bold);
}

.wheel__side {
  display: flex;
  flex: 1 1 380px;
  flex-direction: column;
  gap: var(--space-4);
  min-width: 0;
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
</style>
