<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'
import { ABanner, AButton, AModal, ASkeleton, AStatusPill, ASwitch, useToast } from '@/shared/ui'
import { api, isApiError } from '@/shared/api/http'
import { CodeUnsettledRedemptions, type CurrentAuction } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { commandErrorMessage } from '@/features/auction/commandErrors'
import { twitchConnectUrl, useIntegrationsStore } from '../store'
import { pillOf, statusOf, statusText, twitchErrorText } from '../status'

/**
 * Settings → Twitch channel points (M3-01, M3-07): connect, status with a plain reason, check
 * again, the listening switch and disconnect. The OAuth result in the address is shown app-wide
 * (useIntegrationsApp).
 */
const props = withDefaults(defineProps<{ returnTo?: string }>(), {
  returnTo: '/settings#twitch',
})

const { t } = useI18n()
const fmt = useFormat()
const toast = useToast()
const router = useRouter()
const store = useIntegrationsStore()

const twitch = computed(() => store.twitch)
const state = computed(() => statusOf(twitch.value))
const pill = computed(() => pillOf(twitch.value))
const pillText = computed(() => statusText(twitch.value, t))
const connectHref = computed(() => twitchConnectUrl(props.returnTo))

const detail = computed(() => {
  const item = twitch.value
  switch (state.value) {
    case 'notConnected':
      return t('integrations.intro')
    case 'paused':
      return t('integrations.pausedDetail')
    case 'reconnecting':
      return t('integrations.reconnectingDetail')
    case 'error':
    case 'needs_reauth':
      return twitchErrorText(item?.errorCode, t)
    default:
      return item?.login ? t('integrations.connectedAs', { login: item.login }) : ''
  }
})

function fail(error: unknown) {
  toast.show({ message: commandErrorMessage(error, t, undefined, fmt.num), tone: 'danger' })
}

onMounted(() => {
  void store.load().catch(() => {})
})

// ── listening ──
const switching = ref(false)
const listening = computed({
  get: () => twitch.value?.listening ?? false,
  set: (value: boolean) => void setListening(value),
})

async function setListening(value: boolean) {
  if (switching.value) return
  switching.value = true
  try {
    await store.setListening(value)
    toast.show({
      message: value ? t('integrations.listeningOn') : t('integrations.listeningOff'),
      tone: 'success',
    })
  } catch (error) {
    fail(error)
  } finally {
    switching.value = false
  }
}

// ── check again ──
const checking = ref(false)
async function checkAgain() {
  checking.value = true
  try {
    await store.check()
    toast.show({ message: t('integrations.checking') })
  } catch (error) {
    fail(error)
  } finally {
    checking.value = false
  }
}

// ── disconnect ──
const disconnectOpen = ref(false)
const disconnecting = ref(false)
/** The server's count of open redemptions after a refused disconnect; null = first step. */
const unsettledCount = ref<number | null>(null)
/** Whether a live auction exists, asked after a refused disconnect (null: unknown). */
const liveAuction = ref<boolean | null>(null)

function askDisconnect() {
  unsettledCount.value = null
  liveAuction.value = null
  disconnectOpen.value = true
}

/**
 * The server counts every redemption still open at Twitch: those of ended auctions (the
 * redemptions page, `store.unsettled`), paid bids in the live auction, and ones whose refund or
 * accept is still in progress. Only the first number is known apart (review L4, M22): the rest
 * is called "in the live auction" only when there is one, never inferred from the difference
 * alone.
 */
const ended = computed(() => Math.min(unsettledCount.value ?? 0, store.unsettled))
const inLive = computed(() =>
  liveAuction.value === true ? Math.max(0, (unsettledCount.value ?? 0) - store.unsettled) : 0,
)

/** Fresh numbers for the refused dialog: the unsettled count, and whether an auction is live. */
async function explainRefusal(): Promise<void> {
  const [, live] = await Promise.all([
    store.load().catch(() => {}),
    api.get<CurrentAuction>('/api/v1/auctions/current').then(
      (result) => !!result?.auction && result.auction.status !== 'ended',
      () => null,
    ),
  ])
  liveAuction.value = live
}

function goTo(path: string) {
  disconnectOpen.value = false
  void router.push(path)
}

async function disconnect(force: boolean) {
  disconnecting.value = true
  try {
    await store.disconnect(force)
    disconnectOpen.value = false
    toast.show({ message: t('integrations.disconnected'), tone: 'success' })
  } catch (error) {
    if (isApiError(error, CodeUnsettledRedemptions)) {
      await explainRefusal()
      unsettledCount.value = error.count ?? store.unsettled
      return
    }
    fail(error)
  } finally {
    disconnecting.value = false
  }
}
</script>

<template>
  <article class="twitch-card" data-test="twitch-card">
    <div class="twitch-card__head">
      <span class="twitch-card__tile" :class="{ 'twitch-card__tile--on': store.connected }">
        <span aria-hidden="true">{{ t('integrations.monogram') }}</span>
      </span>
      <div class="twitch-card__name">
        <h3 class="twitch-card__title">{{ t('integrations.title') }}</h3>
        <p class="twitch-card__subtitle">{{ t('integrations.subtitle') }}</p>
      </div>
      <AStatusPill
        v-if="store.status === 'ready'"
        :status="pill"
        :aria-label="t('integrations.statusLabel', { status: pillText })"
        data-test="twitch-status"
      >
        {{ pillText }}
      </AStatusPill>
    </div>

    <div
      v-if="store.status === 'loading' || store.status === 'idle'"
      aria-busy="true"
      :aria-label="t('integrations.title')"
    >
      <ASkeleton shape="text" width="70%" />
    </div>

    <ABanner v-else-if="store.status === 'error'" tone="danger" compact>
      {{ t('integrations.loadFailed') }}
      <template #actions>
        <AButton variant="secondary" size="sm" @click="store.load().catch(() => {})">
          {{ t('common.retry') }}
        </AButton>
      </template>
    </ABanner>

    <template v-else>
      <p
        class="twitch-card__detail"
        :class="{ 'twitch-card__detail--problem': state === 'error' || state === 'needs_reauth' }"
        data-test="twitch-detail"
      >
        {{ detail }}
      </p>

      <ASwitch
        v-if="store.connected && state !== 'needs_reauth'"
        v-model="listening"
        :label="t('integrations.listening')"
        :description="t('integrations.listeningHint')"
        :disabled="switching"
        data-test="twitch-listening"
      />

      <p v-if="store.unsettled > 0" class="twitch-card__unsettled a-num">
        {{ t('integrations.unsettled', { n: fmt.num(store.unsettled) }, store.unsettled) }}
        <RouterLink to="/redemptions" data-test="twitch-unsettled-link">{{
          t('integrations.openRedemptions')
        }}</RouterLink>
      </p>

      <div class="twitch-card__actions">
        <AButton
          v-if="!store.connected"
          :href="connectHref"
          icon-start="plug"
          data-test="twitch-connect"
        >
          {{ t('integrations.connect') }}
        </AButton>
        <template v-else>
          <AButton
            v-if="state === 'needs_reauth'"
            :href="connectHref"
            icon-start="refresh"
            data-test="twitch-reconnect"
          >
            {{ t('integrations.reconnect') }}
          </AButton>
          <AButton
            v-else
            variant="secondary"
            icon-start="refresh"
            :loading="checking"
            data-test="twitch-check"
            @click="checkAgain"
          >
            {{ t('integrations.checkAgain') }}
          </AButton>
          <AButton
            variant="ghost"
            icon-start="x"
            data-test="twitch-disconnect"
            @click="askDisconnect"
          >
            {{ t('integrations.disconnect') }}
          </AButton>
        </template>
      </div>
    </template>

    <AModal
      v-model:open="disconnectOpen"
      :title="
        unsettledCount === null
          ? t('integrations.disconnectTitle')
          : t('integrations.disconnectUnsettledTitle')
      "
      :close-label="t('integrations.close')"
      icon="plug"
      icon-tone="danger"
      :persistent="disconnecting"
    >
      <div class="twitch-card__confirm" data-test="twitch-disconnect-dialog">
        <p v-if="unsettledCount === null">{{ t('integrations.disconnectDescription') }}</p>
        <p v-else class="a-num" data-test="twitch-disconnect-unsettled">
          {{
            t(
              'integrations.disconnectUnsettled',
              { n: fmt.num(unsettledCount), app: t('app.name') },
              unsettledCount,
            )
          }}
        </p>
        <p
          v-if="unsettledCount !== null && inLive > 0"
          class="a-num"
          data-test="twitch-disconnect-live"
        >
          {{ t('integrations.disconnectLive', { n: fmt.num(inLive) }, inLive) }}
        </p>
        <div class="twitch-card__confirm-actions">
          <AButton variant="ghost" :disabled="disconnecting" @click="disconnectOpen = false">
            {{ t('integrations.cancel') }}
          </AButton>
          <AButton
            v-if="unsettledCount !== null && ended > 0"
            variant="secondary"
            data-test="twitch-settle-first"
            @click="goTo('/redemptions')"
          >
            {{ t('integrations.settleFirst') }}
          </AButton>
          <AButton
            v-if="unsettledCount !== null && inLive > 0"
            variant="secondary"
            data-test="twitch-open-board"
            @click="goTo('/')"
          >
            {{ t('integrations.openBoard') }}
          </AButton>
          <AButton
            variant="danger-solid"
            :loading="disconnecting"
            data-test="twitch-disconnect-confirm"
            @click="disconnect(unsettledCount !== null)"
          >
            {{
              unsettledCount === null
                ? t('integrations.disconnectConfirm')
                : t('integrations.disconnectAnyway')
            }}
          </AButton>
        </div>
      </div>
    </AModal>
  </article>
</template>

<style scoped>
.twitch-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.twitch-card__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-3);
}

.twitch-card__tile {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: var(--control-height-md);
  height: var(--control-height-md);
  border-radius: var(--radius-md);
  background: var(--color-surface-3);
  color: var(--color-text-2);
  font-family: var(--font-display);
  font-weight: var(--font-weight-extrabold);
}

.twitch-card__tile--on {
  background: var(--color-accent);
  color: var(--color-on-accent);
}

.twitch-card__name {
  flex: 1 1 200px;
  min-width: 0;
}

.twitch-card__title {
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-bold);
}

.twitch-card__subtitle,
.twitch-card__detail {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.twitch-card__detail--problem {
  color: var(--color-danger);
  font-weight: var(--font-weight-semibold);
}

.twitch-card__unsettled {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  font-size: var(--font-size-md);
}

.twitch-card__unsettled a {
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-semibold);
}

.twitch-card__actions,
.twitch-card__confirm-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}

.twitch-card__confirm {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.twitch-card__confirm-actions {
  justify-content: flex-end;
}
</style>
