<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { ABanner, AButton, AEmptyState, ASkeleton } from '@/shared/ui'
import { getRealtimeClient } from '@/shared/api/ws'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { CodeAuctionNotFound } from '@/shared/api/contract'
import { CodeForbidden } from '@/shared/api/generated/dto'
import AppShell from '@/features/shell/AppShell.vue'
import { useSettingsStore } from '@/features/settings/store'
import { useAuctionStore } from '../store'
import ConnectionBanner from '../components/ConnectionBanner.vue'
import NewAuctionDialog from '../components/NewAuctionDialog.vue'
import BoardTopBar from '../components/BoardTopBar.vue'

const { t } = useI18n()
const store = useAuctionStore()
const settingsStore = useSettingsStore()

const newAuctionOpen = ref(false)

const failureText = computed(() => {
  const failure = store.failure
  if (!failure) return t('errors.unknown')
  if (failure.code === CodeAuctionNotFound) return t('board.notFound')
  if (failure.code === CodeForbidden) return t('board.forbidden')
  return apiErrorMessage(failure, t)
})

function retryConnection() {
  getRealtimeClient().reconnect()
}

function reload() {
  void store.load().catch(() => {})
}

onMounted(() => {
  if (store.phase === 'idle' || store.phase === 'none' || store.phase === 'error') reload()
  void settingsStore.ensureLoaded().catch(() => {})
})

onBeforeUnmount(() => {
  store.leave()
})
</script>

<template>
  <AppShell wide>
    <div class="board">
      <ConnectionBanner :status="store.connection" @retry="retryConnection" />

      <section
        v-if="store.phase === 'loading' || store.phase === 'idle'"
        class="board__loading"
        :aria-label="t('board.loading')"
        aria-busy="true"
        data-test="board-loading"
      >
        <ASkeleton shape="text" width="40%" height="28px" />
        <ASkeleton v-for="n in 6" :key="n" shape="block" height="46px" />
      </section>

      <AEmptyState
        v-else-if="store.phase === 'none'"
        :title="t('board.noneTitle')"
        :description="t('board.noneDescription')"
        icon="gavel"
        tone="accent"
        :heading-level="1"
        data-test="board-none"
      >
        <AButton icon-start="plus" data-test="board-new-auction" @click="newAuctionOpen = true">
          {{ t('board.newAuction') }}
        </AButton>
        <RouterLink to="/history" class="board__link">{{ t('board.openHistory') }}</RouterLink>
      </AEmptyState>

      <div v-else-if="store.phase === 'error'" class="board__error" data-test="board-error">
        <h1 class="a-text-h1">{{ t('board.errorTitle') }}</h1>
        <ABanner tone="danger">
          {{ failureText }}
          <template #actions>
            <AButton variant="secondary" size="sm" @click="reload">{{ t('common.retry') }}</AButton>
          </template>
        </ABanner>
      </div>

      <template v-else-if="store.live">
        <BoardTopBar
          :custom-types="settingsStore.settings.auctionTypes"
          @new-auction="newAuctionOpen = true"
        />
      </template>
    </div>

    <NewAuctionDialog
      v-model:open="newAuctionOpen"
      :custom-types="settingsStore.settings.auctionTypes"
    />
  </AppShell>
</template>

<style scoped>
.board {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  min-width: 0;
}

.board__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
}

.board__error {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  max-width: 720px;
}

.board__link {
  align-self: center;
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-semibold);
}
</style>
