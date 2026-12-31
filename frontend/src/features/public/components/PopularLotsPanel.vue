<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABadge, ABanner, AButton, AConsoleLogo, AEmptyState, ASkeleton, ATabs } from '@/shared/ui'
import { BuiltinAuctionTypes, type BuiltinAuctionType } from '@/shared/api/contract'
import type { PublicPopularLot } from '@/shared/api/generated/dto'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useFormat } from '@/shared/i18n/format'
import { publicApi } from '../api'
import LotLinks from './LotLinks.vue'

/**
 * M5-03: the lots that appeared in the most auctions, per lot type (matched by link, else by
 * name, m5-design §2.3), last 366 days. No amounts: auctions, bidders and wins only (PD5-24).
 */
const props = defineProps<{ handle: string }>()

const { t } = useI18n()
const fmt = useFormat()

const type = ref<BuiltinAuctionType>('games')
const tabs = computed(() =>
  BuiltinAuctionTypes.map((id) => ({ id, label: t(`auctionTypes.${id}`) })),
)
const items = shallowRef<PublicPopularLot[]>([])
const status = ref<'loading' | 'ready' | 'error'>('loading')
const failure = ref('')

let request: AbortController | undefined

async function load() {
  request?.abort()
  const mine = new AbortController()
  request = mine
  status.value = 'loading'
  try {
    const list = await publicApi.lots(props.handle, type.value, mine.signal)
    if (request !== mine) return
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
  <section class="popular" aria-labelledby="popular-title">
    <div>
      <h2 id="popular-title" class="popular__title">{{ t('public.popular.title') }}</h2>
      <p class="popular__lead">{{ t('public.popular.lead') }}</p>
    </div>
    <ATabs v-model="type" :tabs="tabs" :label="t('public.popular.typeLabel')">
      <template v-for="tab in tabs" :key="tab.id" #[tab.id]>
        <template v-if="tab.id === type">
          <div v-if="status === 'loading'" class="popular__list" aria-busy="true" role="status">
            <span class="a-visually-hidden">{{ t('public.loading') }}</span>
            <ASkeleton v-for="n in 4" :key="n" shape="block" height="44px" />
          </div>
          <ABanner v-else-if="status === 'error'" tone="danger">
            {{ t('public.popular.failed') }} {{ failure }}
            <template #actions>
              <AButton variant="secondary" size="sm" @click="load">{{ t('common.retry') }}</AButton>
            </template>
          </ABanner>
          <AEmptyState
            v-else-if="items.length === 0"
            :title="t('public.popular.empty')"
            icon="star"
            :heading-level="3"
            compact
          />
          <ol v-else class="popular__list" data-test="popular-lots">
            <li v-for="(item, index) in items" :key="`${index}-${item.name}`" class="lot">
              <span class="lot__rank a-num">{{ index + 1 }}</span>
              <span class="lot__name">
                <span data-testid="truncation-check" data-test="popular-name">{{ item.name }}</span>
                <AConsoleLogo
                  v-if="item.exclusive"
                  class="lot__console"
                  :console="item.exclusive"
                  :label="t(`lots.exclusive.${item.exclusive}`)"
                />
              </span>
              <LotLinks :links="item.links" :name="item.name" />
              <span class="lot__stats a-num">
                <span>{{
                  t('public.popular.auctions', { n: fmt.num(item.auctions) }, item.auctions)
                }}</span>
                <span>{{
                  t('public.popular.bidders', { n: fmt.num(item.bidders) }, item.bidders)
                }}</span>
                <ABadge v-if="item.wins > 0" tone="accent" size="sm">{{
                  t('public.popular.wins', { n: fmt.num(item.wins) }, item.wins)
                }}</ABadge>
              </span>
            </li>
          </ol>
        </template>
      </template>
    </ATabs>
  </section>
</template>

<style scoped>
.popular {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.popular__title {
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-medium);
}

.popular__lead {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.popular__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: var(--space-2) 0 0;
  padding: 0;
  list-style: none;
}

.lot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1) var(--space-3);
  min-height: 44px;
  padding: var(--space-1-5) 0;
  border-top: var(--border-width) solid var(--color-border);
}

.lot__rank {
  flex: 0 0 var(--space-6);
  color: var(--color-text-2);
  font-weight: var(--font-weight-semibold);
}

.lot__name {
  flex: 1 1 140px;
  min-width: 0;
  font-weight: var(--font-weight-semibold);
  overflow-wrap: anywhere;
}

.lot__console {
  margin-left: var(--space-1-5);
}

.lot__stats {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1) var(--space-3);
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}
</style>
