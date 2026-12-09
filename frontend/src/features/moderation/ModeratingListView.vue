<script setup lang="ts">
import { onBeforeUnmount, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { ABadge, ABanner, AButton, AEmptyState, AIcon, ASkeleton } from '@/shared/ui'
import { getRealtimeClient } from '@/shared/api/ws'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useAuthStore } from '@/features/auth/store'
import ModerationFrame from './components/ModerationFrame.vue'
import { useModerationStore } from './store'

/**
 * `/mod` (M4-08): the streamers this user moderates, each with its live auction, linking to
 * `/mod/:handle`. Signed-in users only; no handle needed.
 */
const { t, te } = useI18n()
const auth = useAuthStore()
const moderation = useModerationStore()

function presetLabel(preset: string): string {
  return te(`moderators.presets.${preset}`) ? t(`moderators.presets.${preset}`) : ''
}

function reload() {
  void moderation.load().catch(() => {})
}

let releaseSocket: (() => void) | undefined

// Always fresh: an invite may have been accepted, or a grant removed, since the list was read.
// Hold the realtime socket while this page is open so live auction and grant updates arrive.
onMounted(() => {
  releaseSocket = getRealtimeClient().hold()
  reload()
})

onBeforeUnmount(() => {
  releaseSocket?.()
  releaseSocket = undefined
})
</script>

<template>
  <ModerationFrame>
    <div class="mod-list">
      <div class="mod-list__head">
        <h1 class="mod-list__title">{{ t('moderating.title') }}</h1>
        <p class="mod-list__lead">{{ t('moderating.lead') }}</p>
      </div>

      <div
        v-if="moderation.status === 'loading' || moderation.status === 'idle'"
        class="mod-list__loading"
        :aria-label="t('moderating.loading')"
        aria-busy="true"
        data-test="mod-list-loading"
      >
        <ASkeleton v-for="n in 3" :key="n" shape="block" height="72px" />
      </div>

      <ABanner v-else-if="moderation.status === 'error'" tone="danger" data-test="mod-list-error">
        {{ t('moderating.loadFailed') }} {{ apiErrorMessage(moderation.failure, t) }}
        <template #actions>
          <AButton variant="secondary" size="sm" @click="reload">{{ t('common.retry') }}</AButton>
        </template>
      </ABanner>

      <AEmptyState
        v-else-if="moderation.items.length === 0"
        :title="t('moderating.emptyTitle')"
        :description="t('moderating.emptyDescription')"
        icon="users"
        tone="accent"
        :heading-level="2"
        data-test="mod-list-empty"
      >
        <RouterLink v-if="auth.hasHandle" to="/" class="mod-list__link">
          {{ t('moderating.ownBoard') }}
        </RouterLink>
        <RouterLink v-else to="/onboarding/handle" class="mod-list__link">
          {{ t('moderating.startOwn') }}
        </RouterLink>
      </AEmptyState>

      <ul v-else class="mod-list__items" :aria-label="t('moderating.listLabel')">
        <li v-for="item in moderation.items" :key="item.streamerId">
          <RouterLink
            :to="`/mod/${item.streamerHandle}`"
            class="mod-list__item"
            :data-test="`mod-item-${item.streamerHandle}`"
          >
            <span class="mod-list__who">
              <span class="mod-list__name">{{ item.streamerName }}</span>
              <span class="mod-list__handle">@{{ item.streamerHandle }}</span>
            </span>
            <span class="mod-list__facts">
              <ABadge v-if="presetLabel(item.preset)" tone="neutral" size="sm">
                {{ presetLabel(item.preset) }}
              </ABadge>
              <template v-if="item.liveAuction">
                <ABadge tone="success" size="sm" dot="solid" data-test="mod-item-live">
                  {{ t('topBar.live') }}
                </ABadge>
                <span class="mod-list__auction">{{ item.liveAuction.name }}</span>
              </template>
              <span v-else class="mod-list__muted">{{ t('moderating.noLive') }}</span>
            </span>
            <AIcon name="chevron-right" :size="20" class="mod-list__chevron" />
          </RouterLink>
        </li>
      </ul>
    </div>
  </ModerationFrame>
</template>

<style scoped>
.mod-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.mod-list__title {
  font-family: var(--font-display);
  font-size: var(--font-size-6xl);
  font-weight: var(--font-weight-medium);
}

.mod-list__lead,
.mod-list__muted,
.mod-list__handle {
  color: var(--color-text-2);
}

.mod-list__muted {
  font-size: var(--font-size-sm);
}

.mod-list__loading,
.mod-list__items {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  list-style: none;
}

.mod-list__item {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-3);
  min-height: var(--control-height-lg);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
  color: var(--color-text);
  text-decoration: none;
}

.mod-list__item:hover {
  background: var(--color-surface-2);
}

.mod-list__who {
  display: flex;
  flex: 1 1 160px;
  flex-direction: column;
  min-width: 0;
  overflow-wrap: anywhere;
}

.mod-list__name {
  font-weight: var(--font-weight-medium);
}

.mod-list__facts {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1-5);
  min-width: 0;
}

.mod-list__auction {
  min-width: 0;
  overflow-wrap: anywhere;
}

.mod-list__chevron {
  flex: none;
  margin-inline-start: auto;
  color: var(--color-text-3);
}

.mod-list__link {
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}
</style>
