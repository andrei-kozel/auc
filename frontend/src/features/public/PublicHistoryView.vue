<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { AAvatar, AIcon, ASkeleton, ATabs } from '@/shared/ui'
import type { PublicStreamer } from '@/shared/api/generated/dto'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { publicApi } from './api'
import { publicFailure, type PublicFailure } from './errors'
import { useLiveNow } from './useLiveNow'
import { usePageMeta } from './usePageMeta'
import PublicLayout from './components/PublicLayout.vue'
import PublicFailureState from './components/PublicFailureState.vue'
import AuctionsPanel from './components/AuctionsPanel.vue'
import ParticipantsPanel from './components/ParticipantsPanel.vue'
import PopularLotsPanel from './components/PopularLotsPanel.vue'

/**
 * `/@handle` (M5-01, M5-03, M5-04; m5-design §9.1): the streamer's public history. Anonymous and
 * cookie-free; tabs Auctions · Participants (only when the streamer shows nicknames) · Popular
 * lots. On a phone the name and the link to the live page are one row, so that the auctions start
 * near the top (PG-04).
 */
const props = defineProps<{ handle: string }>()

const { t } = useI18n()

type Tab = 'auctions' | 'participants' | 'lots'

const profile = shallowRef<PublicStreamer | null>(null)
const status = ref<'loading' | 'ready' | 'error'>('loading')
const failure = ref<PublicFailure>('other')
const failureDetail = ref('')
const tab = ref<Tab>('auctions')
/** Panels mount on first visit and then stay (their filters survive tab switches). */
const visited = ref(new Set<Tab>(['auctions']))

watch(tab, (next) => {
  if (!visited.value.has(next)) visited.value = new Set([...visited.value, next])
})

const tabs = computed(() => [
  { id: 'auctions' as const, label: t('public.tabs.auctions') },
  ...(profile.value?.showNicknames
    ? [{ id: 'participants' as const, label: t('public.tabs.participants') }]
    : []),
  { id: 'lots' as const, label: t('public.tabs.lots') },
])

const { live, ask: askLive, forget: forgetLive } = useLiveNow(() => props.handle)

let request: AbortController | undefined

async function load() {
  request?.abort()
  const mine = new AbortController()
  request = mine
  status.value = 'loading'
  try {
    const result = await publicApi.streamer(props.handle, mine.signal)
    if (request !== mine) return
    profile.value = result
    if (!result.showNicknames && tab.value === 'participants') tab.value = 'auctions'
    status.value = result.private ? 'error' : 'ready'
    if (result.private) failure.value = 'private'
  } catch (error) {
    if (request !== mine || mine.signal.aborted) return
    failure.value = publicFailure(error)
    failureDetail.value = apiErrorMessage(error, t)
    status.value = 'error'
  }
}

watch(
  () => props.handle,
  () => {
    tab.value = 'auctions'
    visited.value = new Set(['auctions'])
    forgetLive()
    void load()
  },
  { immediate: true },
)
onBeforeUnmount(() => request?.abort())

const name = computed(() => profile.value?.displayName || props.handle)

usePageMeta({
  title: () => `@${props.handle}`,
  noindex: () => status.value === 'error' && failure.value !== 'other',
})
</script>

<template>
  <PublicLayout :handle="handle" :report-target="{ kind: 'page' }">
    <section v-if="status === 'loading'" class="hero" aria-busy="true" role="status">
      <span class="a-visually-hidden">{{ t('public.loading') }}</span>
      <ASkeleton shape="circle" width="72px" height="72px" />
      <ASkeleton shape="text" width="40%" height="28px" />
    </section>

    <PublicFailureState
      v-else-if="status === 'error'"
      :failure="failure"
      :detail="failureDetail"
      @retry="load"
    />

    <template v-else-if="profile">
      <section class="hero" :aria-label="t('public.streamer')">
        <AAvatar class="hero__avatar" :name="name" size="lg" decorative />
        <div class="hero__text">
          <h1 class="hero__name" data-testid="truncation-check" data-test="public-name">
            {{ name }}
          </h1>
          <p class="hero__lead">{{ t('public.lead', { name }) }}</p>
        </div>
        <RouterLink
          :to="{ name: 'public-live', params: { handle } }"
          class="hero__live"
          :class="{ 'hero__live--on': live }"
          data-test="public-live-link"
        >
          <AIcon name="tv" :size="16" />
          <!-- Both texts keep their room, so nothing moves when the answer comes. -->
          <span class="hero__live-text">
            <span class="hero__live-on" data-test="public-live-on"
              ><span class="hero__full">{{ t('public.liveLink') }}</span
              ><span class="hero__short">{{ t('public.liveShort') }}</span></span
            >
            <span class="hero__live-off" data-test="public-live-off"
              ><span class="hero__full">{{ t('public.livePage') }}</span
              ><span class="hero__short">{{ t('public.livePageShort') }}</span></span
            >
          </span>
        </RouterLink>
      </section>

      <ATabs v-model="tab" :tabs="tabs" :label="t('public.tabs.label')">
        <template #auctions>
          <AuctionsPanel
            :handle="handle"
            :show-nicknames="profile.showNicknames"
            @shown="askLive"
          />
        </template>
        <template v-if="profile.showNicknames" #participants>
          <ParticipantsPanel v-if="visited.has('participants')" :handle="handle" />
        </template>
        <template #lots>
          <PopularLotsPanel v-if="visited.has('lots')" :handle="handle" />
        </template>
      </ATabs>
    </template>
  </PublicLayout>
</template>

<style scoped>
.hero {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-4) var(--space-5);
  padding: var(--space-6);
  border-radius: var(--radius-xl);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.hero__text {
  flex: 1 1 220px;
  min-width: 0;
}

.hero__name {
  font-family: var(--font-display);
  font-size: var(--font-size-8xl);
  font-weight: var(--font-weight-semibold);
  line-height: 1.1;
  overflow-wrap: anywhere;
}

.hero__lead {
  margin-top: var(--space-1);
  color: var(--color-text-2);
}

.hero__live {
  display: inline-flex;
  flex: none;
  align-items: center;
  gap: var(--space-2);
  min-height: var(--control-height-md);
  padding: 0 var(--space-4);
  border: var(--border-width) solid var(--color-border);
  border-radius: var(--radius-control);
  background: var(--color-surface-2);
  color: var(--color-text);
  font-weight: var(--font-weight-semibold);
  text-decoration: none;
}

.hero__live:hover {
  background: var(--color-surface-3);
}

.hero__live--on {
  border-color: transparent;
  background: var(--color-accent);
  color: var(--color-on-accent);
}

.hero__live--on:hover {
  background: var(--color-accent-2);
}

.hero__live-text {
  display: grid;
  justify-items: center;
}

.hero__live-text > * {
  grid-area: 1 / 1;
}

.hero__live:not(.hero__live--on) .hero__live-on,
.hero__live--on .hero__live-off {
  visibility: hidden;
}

.hero__short {
  display: none;
}

@media (max-width: 640px) {
  .hero {
    flex-wrap: nowrap;
    gap: var(--space-3);
    padding: var(--space-3) var(--space-4);
    border-radius: var(--radius-lg);
  }

  .hero__avatar {
    width: 36px;
    height: 36px;
    font-size: var(--font-size-md);
  }

  .hero__text {
    flex-basis: 0;
  }

  .hero__name {
    font-size: var(--font-size-3xl);
  }

  .hero__live {
    padding: 0 var(--space-3);
  }

  .hero__lead,
  .hero__full {
    display: none;
  }

  .hero__short {
    display: inline;
  }
}
</style>
