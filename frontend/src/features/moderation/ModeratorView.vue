<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'
import { ABadge, ABanner, AButton, ABackLink, AEmptyState, ASkeleton, useToast } from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import { getRealtimeClient } from '@/shared/api/ws'
import { CodeAuctionNotFound, type DisplayView } from '@/shared/api/contract'
import { PermissionNameViewAmounts } from '@/shared/api/generated/commands'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useSettingsStore } from '@/features/settings/store'
import { useAuctionStore } from '@/features/auction/store'
import BoardSkeleton from '@/features/auction/components/BoardSkeleton.vue'
import ConnectionBanner from '@/features/auction/components/ConnectionBanner.vue'
import ModerationFrame from './components/ModerationFrame.vue'
import ModeratorBoard from './components/ModeratorBoard.vue'
import LeaveDialog from './components/LeaveDialog.vue'
import ModTabs from './components/ModTabs.vue'
import { useModerationStore } from './store'
import { useWideLayout } from './useWideLayout'

/**
 * `/mod/:handle` (M4-08, m4-design §8): the live auction of a streamer this user moderates.
 * From 1024 px the board components (desktop); below, the one-column phone layout. Follows the
 * streamer's next auction by itself, shows the streamer's Hide amounts / Show chances (PD-15),
 * and offers Leave (PD-23). Access that ends while open (removed, left in another tab) shows
 * "access ended" and stops following.
 */
const props = defineProps<{ handle: string }>()

const { t, te } = useI18n()
const router = useRouter()
const toast = useToast()
const moderation = useModerationStore()
const store = useAuctionStore()
const settings = useSettingsStore()
const wide = useWideLayout()

const handleKey = computed(() => props.handle.trim().toLowerCase())
const item = computed(() => moderation.byHandle(props.handle))
/** Shown before the list answers: hide everything rather than reveal a blind auction. */
const unknownDisplay: DisplayView = { hideAmounts: true, showChances: false, pinning: true }
const display = computed(() => item.value?.display ?? unknownDisplay)
const hideAmounts = computed(() => settings.effectiveHideAmounts)
const streamerName = computed(() => item.value?.streamerName ?? `@${props.handle}`)
/** The dashboard is all amounts: its tab needs View amounts (M5-05). */
const canSeeDashboard = computed(
  () => item.value?.permissions.includes(PermissionNameViewAmounts) ?? false,
)
const presetLabel = computed(() => {
  const preset = item.value?.preset
  return preset && te(`moderators.presets.${preset}`) ? t(`moderators.presets.${preset}`) : ''
})

/** The user was on this streamer's team during this visit (so a missing row means removed). */
const wasModerator = ref(false)
const leaveOpen = ref(false)
const leaving = ref(false)
/** Left with the button: the page is on its way to /mod, not "access ended". */
const left = ref(false)

const view = computed(() => {
  if (left.value) return 'leaving'
  if (store.phase === 'forbidden') return 'accessEnded'
  if (!item.value) {
    if (moderation.status === 'error') return 'listError'
    if (moderation.status !== 'ready') return 'loading'
    return wasModerator.value ? 'accessEnded' : 'notModerator'
  }
  if (store.live) return 'board'
  if (store.phase === 'error') return 'auctionError'
  if (store.phase === 'loading') return 'loading'
  if (!item.value.liveAuction) return 'noAuction'
  return 'loading'
})

const auctionErrorText = computed(() => {
  const failure = store.failure
  if (failure?.code === CodeAuctionNotFound) return t('board.notFound')
  return apiErrorMessage(failure, t)
})

function loadList() {
  void moderation.load().catch(() => {})
}

function follow(auctionId: string) {
  void store.loadFor(auctionId).catch(() => {})
}

function retry() {
  const id = item.value?.liveAuction?.id
  if (id) follow(id)
  else loadList()
}

/** Bumped on handle change and unmount so a late Leave response cannot disturb another board. */
let visitEpoch = 0
let releaseSocket: (() => void) | undefined

// Another streamer in the same view (a link from /mod/a to /mod/b): start over.
// Keyed on the normalized handle so case-only URL changes do not clear the active auction.
watch(handleKey, () => {
  visitEpoch += 1
  wasModerator.value = false
  left.value = false
  leaving.value = false
  leaveOpen.value = false
  store.leave()
})
watch(
  item,
  (next) => {
    if (next) wasModerator.value = true
  },
  { immediate: true },
)
// The streamer's display settings apply here (PD-15), until this page closes.
watch(display, (next) => settings.setModeratedDisplay(next), { immediate: true })
// Follow the live auction; a new one (the streamer started the next) replaces the old. When
// the list says none, an auction already shown stays (its end arrives over the socket). After
// access ended nothing is followed again on this visit, even if a list read raced the removal.
watch(
  () => item.value?.liveAuction?.id,
  (id) => {
    if (!id || left.value || store.phase === 'forbidden' || id === store.current?.id) return
    follow(id)
  },
  { immediate: true },
)
// Access ended over the socket (`forbidden`): the list is read again so /mod is current.
watch(
  () => store.phase,
  (phase) => {
    if (phase === 'forbidden' && !left.value) loadList()
  },
)

async function confirmLeave() {
  const target = item.value
  if (!target || leaving.value) return
  const mine = visitEpoch
  leaving.value = true
  try {
    await moderation.leave(target.streamerId)
  } catch (error) {
    if (mine !== visitEpoch) return
    // Already gone (removed meanwhile): the outcome the user asked for.
    if (!isApiError(error) || error.status !== 404) {
      toast.show({
        message: `${t('moderating.leaveFailed')} ${apiErrorMessage(error, t)}`,
        tone: 'danger',
      })
      leaving.value = false
      return
    }
  }
  if (mine !== visitEpoch) return
  leaving.value = false
  left.value = true
  leaveOpen.value = false
  store.leave()
  toast.show({ message: t('moderating.left', { name: target.streamerName }), tone: 'success' })
  await router.push('/mod')
}

function retryConnection() {
  getRealtimeClient().reconnect()
}

onMounted(() => {
  releaseSocket = getRealtimeClient().hold()
  loadList()
})

onBeforeUnmount(() => {
  visitEpoch += 1
  releaseSocket?.()
  releaseSocket = undefined
  store.leave()
  settings.setModeratedDisplay(null)
})
</script>

<template>
  <ModerationFrame :wide="wide" :bare="!wide && view === 'board'">
    <div class="mod-view" :class="{ 'mod-view--wide': wide }">
      <!-- On a phone the board's own header has all of this (PhoneHeader). -->
      <div v-if="wide || view !== 'board'" class="mod-view__context">
        <ABackLink
          :label="t('moderating.back')"
          to="/mod"
          :icon-only="!wide"
          class="mod-view__back"
          data-test="mod-back"
        />
        <p class="mod-view__streamer" data-test="mod-streamer">
          {{ t('moderating.streamerBoard', { name: streamerName }) }}
          <ABadge v-if="presetLabel" tone="neutral" size="sm">{{ presetLabel }}</ABadge>
        </p>
        <AButton
          v-if="wide && item && view !== 'leaving'"
          variant="secondary"
          icon-start="log-out"
          data-test="mod-leave"
          @click="leaveOpen = true"
        >
          {{ t('moderating.leave') }}
        </AButton>
      </div>

      <ModTabs
        v-if="
          canSeeDashboard &&
          view !== 'leaving' &&
          view !== 'accessEnded' &&
          (wide || !['board', 'loading'].includes(view))
        "
        :handle="handleKey"
        current="board"
      />

      <ConnectionBanner
        v-if="view === 'board'"
        :status="store.connection"
        @retry="retryConnection"
      />

      <!-- The tabs' place, until the list says whether there are any (most moderators see amounts). -->
      <ASkeleton
        v-if="wide && view === 'loading' && !item"
        shape="block"
        height="52px"
        data-test="mod-tabs-loading"
      />

      <BoardSkeleton
        v-if="view === 'loading' || view === 'leaving'"
        :label="t('board.loading')"
        :compact="!wide"
        headless
        data-test="mod-loading"
      />

      <ABanner v-else-if="view === 'listError'" tone="danger" data-test="mod-list-error">
        {{ t('moderating.loadFailed') }} {{ apiErrorMessage(moderation.failure, t) }}
        <template #actions>
          <AButton variant="secondary" size="sm" @click="loadList">{{ t('common.retry') }}</AButton>
        </template>
      </ABanner>

      <div v-else-if="view === 'accessEnded'" class="mod-view__notice" data-test="mod-access-ended">
        <h1 class="mod-view__h1">{{ t('board.accessRemovedTitle') }}</h1>
        <ABanner tone="danger">{{ t('moderating.accessEnded', { name: streamerName }) }}</ABanner>
        <RouterLink to="/mod" class="mod-view__link">{{ t('moderating.back') }}</RouterLink>
      </div>

      <AEmptyState
        v-else-if="view === 'notModerator'"
        :title="t('moderating.notModeratorTitle', { handle })"
        :description="t('moderating.notModeratorDescription')"
        icon="shield"
        :heading-level="1"
        data-test="mod-not-moderator"
      >
        <RouterLink to="/mod" class="mod-view__link">{{ t('moderating.back') }}</RouterLink>
      </AEmptyState>

      <AEmptyState
        v-else-if="view === 'noAuction'"
        :title="t('moderating.noAuctionTitle', { name: streamerName })"
        :description="t('moderating.noAuctionDescription', { name: streamerName })"
        icon="gavel"
        tone="accent"
        :heading-level="1"
        data-test="mod-no-auction"
      />

      <div v-else-if="view === 'auctionError'" class="mod-view__notice" data-test="mod-error">
        <h1 class="mod-view__h1">{{ t('board.errorTitle') }}</h1>
        <ABanner tone="danger">
          {{ auctionErrorText }}
          <template #actions>
            <AButton variant="secondary" size="sm" @click="retry">{{ t('common.retry') }}</AButton>
          </template>
        </ABanner>
      </div>

      <ModeratorBoard
        v-else-if="view === 'board' && item"
        :moderating="item"
        :display="display"
        :hide-amounts="hideAmounts"
        :wide="wide"
        :leaving="leaving"
        :dashboard="canSeeDashboard ? `/mod/${handleKey}/dashboard` : undefined"
        @leave="leaveOpen = true"
      />

      <!-- No live auction: Leave stays reachable on a phone too. -->
      <AButton
        v-if="!wide && item && (view === 'noAuction' || view === 'auctionError')"
        variant="secondary"
        icon-start="log-out"
        block
        data-test="mod-leave-phone"
        @click="leaveOpen = true"
      >
        {{ t('moderating.leave') }}
      </AButton>
    </div>

    <LeaveDialog
      v-model:open="leaveOpen"
      :name="streamerName"
      :busy="leaving"
      @confirm="confirmLeave"
    />
  </ModerationFrame>
</template>

<style scoped>
.mod-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
}

.mod-view--wide {
  gap: var(--space-4);
}

.mod-view__context {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1) var(--space-3);
}

.mod-view__back.a-back-link--icon {
  margin-inline: calc(-1 * var(--space-3)) calc(-1 * var(--space-2));
}

.mod-view__streamer {
  display: flex;
  flex: 1 1 auto;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  color: var(--color-text-2);
  overflow-wrap: anywhere;
}

.mod-view__notice {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.mod-view__h1 {
  font-family: var(--font-display);
  font-size: var(--font-size-6xl);
  font-weight: var(--font-weight-medium);
}

.mod-view__link {
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}
</style>
