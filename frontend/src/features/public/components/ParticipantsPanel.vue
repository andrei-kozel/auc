<script setup lang="ts">
import { onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AAvatar, ABanner, AButton, AEmptyState, ASkeleton } from '@/shared/ui'
import type { PublicParticipant } from '@/shared/api/generated/dto'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useFormat } from '@/shared/i18n/format'
import { publicApi } from '../api'
import TypeFilter from './TypeFilter.vue'

/** M5-03: the most active participants of the last 366 days, by bids (only with nicknames on). */
const props = defineProps<{ handle: string }>()

const { t } = useI18n()
const fmt = useFormat()

const type = ref('')
const items = shallowRef<PublicParticipant[]>([])
const hidden = ref(false)
const status = ref<'loading' | 'ready' | 'error'>('loading')
const failure = ref('')

let request: AbortController | undefined

async function load() {
  request?.abort()
  const mine = new AbortController()
  request = mine
  status.value = 'loading'
  try {
    const list = await publicApi.participants(props.handle, type.value || undefined, mine.signal)
    if (request !== mine) return
    hidden.value = list.hidden
    items.value = list.items ?? []
    status.value = 'ready'
  } catch (error) {
    if (request !== mine || mine.signal.aborted) return
    failure.value = apiErrorMessage(error, t)
    status.value = 'error'
  }
}

watch(
  () => [props.handle, type.value] as const,
  () => void load(),
  { immediate: true },
)
onBeforeUnmount(() => request?.abort())
</script>

<template>
  <section class="people" aria-labelledby="people-title">
    <div class="people__head">
      <h2 id="people-title" class="people__title">{{ t('public.participants.title') }}</h2>
      <p class="people__lead">{{ t('public.participants.lead') }}</p>
    </div>
    <TypeFilter v-model="type" :label="t('public.filters.type')" />

    <div v-if="status === 'loading'" class="people__list" aria-busy="true" role="status">
      <span class="a-visually-hidden">{{ t('public.loading') }}</span>
      <ASkeleton v-for="n in 5" :key="n" shape="block" height="46px" />
    </div>
    <ABanner v-else-if="status === 'error'" tone="danger">
      {{ t('public.participants.failed') }} {{ failure }}
      <template #actions>
        <AButton variant="secondary" size="sm" @click="load">{{ t('common.retry') }}</AButton>
      </template>
    </ABanner>
    <ABanner v-else-if="hidden" tone="info" data-test="participants-hidden">{{
      t('public.nicknamesOff')
    }}</ABanner>
    <AEmptyState
      v-else-if="items.length === 0"
      :title="t('public.participants.empty')"
      icon="users"
      :heading-level="3"
      compact
    />
    <ol v-else class="people__list" data-test="participants">
      <li v-for="(item, index) in items" :key="item.nickname" class="person">
        <span class="person__rank a-num" :class="{ 'person__rank--top': index < 3 }">{{
          index + 1
        }}</span>
        <AAvatar :name="item.nickname" size="sm" tone="soft" decorative />
        <span class="person__name" data-testid="truncation-check" data-test="participant-name">{{
          item.nickname
        }}</span>
        <span class="person__stats a-num">
          <span>{{ t('public.participants.bids', { n: fmt.num(item.bids) }, item.bids) }}</span>
          <span>{{
            t('public.participants.auctions', { n: fmt.num(item.auctions) }, item.auctions)
          }}</span>
          <span v-if="item.wins > 0">{{
            t('public.participants.wins', { n: fmt.num(item.wins) }, item.wins)
          }}</span>
        </span>
      </li>
    </ol>
  </section>
</template>

<style scoped>
.people {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.people__title {
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-medium);
}

.people__lead {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.people__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  list-style: none;
}

.person {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1) var(--space-3);
  min-height: 46px;
  padding: var(--space-1-5) 0;
  border-top: var(--border-width) solid var(--color-border);
}

.person__rank {
  flex: 0 0 var(--space-6);
  color: var(--color-text-2);
  font-weight: var(--font-weight-semibold);
}

.person__rank--top {
  color: var(--color-accent-fg);
}

.person__name {
  flex: 1 1 120px;
  min-width: 0;
  font-weight: var(--font-weight-semibold);
  overflow-wrap: anywhere;
}

.person__stats {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1) var(--space-3);
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}
</style>
