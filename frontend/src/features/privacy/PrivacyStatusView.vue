<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import { ABanner, AButton, ASkeleton } from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import { CodeNotFound, type PrivacyStatus } from '@/shared/api/generated/dto'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useFormat } from '@/shared/i18n/format'
import PublicLayout from '@/features/public/components/PublicLayout.vue'
import { usePageMeta } from '@/features/public/usePageMeta'
import { parseStatusFragment, privacyApi } from './api'

/**
 * `/privacy/status#id=…&k=…` (M5-09): where a privacy request stands. The id and token come
 * from the fragment, which browsers never send to a server. A wrong token and an unknown id get
 * the same answer.
 */
const { t } = useI18n()
const fmt = useFormat()
const route = useRoute()

const status = shallowRef<PrivacyStatus>()
const phase = ref<'missing' | 'loading' | 'notFound' | 'error' | 'ready'>('loading')
const failure = ref<unknown>()
const request = computed(() => parseStatusFragment(route.hash))

usePageMeta({ title: () => t('privacy.status.title'), noindex: () => true })

let gen = 0

async function load() {
  const mine = ++gen
  const body = request.value
  if (!body) {
    status.value = undefined
    failure.value = undefined
    phase.value = 'missing'
    return
  }
  phase.value = 'loading'
  try {
    const next = await privacyApi.status(body)
    if (mine !== gen) return
    status.value = next
    phase.value = 'ready'
  } catch (error) {
    if (mine !== gen) return
    failure.value = error
    phase.value = isApiError(error, CodeNotFound) ? 'notFound' : 'error'
  }
}
watch(request, () => void load(), { immediate: true })
</script>

<template>
  <PublicLayout>
    <div class="status">
      <h1 class="status__title" data-testid="truncation-check">{{ t('privacy.status.title') }}</h1>
      <div v-if="phase === 'loading'" class="status__card" aria-busy="true">
        <ASkeleton v-for="n in 3" :key="n" shape="block" height="40px" />
      </div>
      <p v-else-if="phase === 'missing'" class="status__card" data-test="status-missing">
        {{ t('privacy.status.missing') }}
      </p>
      <p v-else-if="phase === 'notFound'" class="status__card" data-test="status-not-found">
        {{ t('privacy.status.notFound') }}
      </p>
      <ABanner v-else-if="phase === 'error'" tone="danger">
        {{ apiErrorMessage(failure, t) }}
        <template #actions>
          <AButton variant="secondary" size="sm" @click="load">{{ t('common.retry') }}</AButton>
        </template>
      </ABanner>
      <dl v-else-if="status" class="status__card status__facts" data-test="status-ready">
        <div class="status__row">
          <dt>{{ t('privacy.status.kind') }}</dt>
          <dd>{{ t(`privacy.kinds.${status.kind === 'access' ? 'access' : 'erasure'}.title`) }}</dd>
        </div>
        <div class="status__row">
          <dt>{{ t('privacy.status.state') }}</dt>
          <dd data-test="status-state">
            {{
              ['open', 'running', 'done', 'rejected', 'failed'].includes(status.status)
                ? t(`privacy.status.states.${status.status}`)
                : status.status
            }}
          </dd>
        </div>
        <div class="status__row">
          <dt>{{ t('privacy.status.created') }}</dt>
          <dd>{{ fmt.dateTime(status.createdAt) }}</dd>
        </div>
        <div v-if="status.closedAt" class="status__row">
          <dt>{{ t('privacy.status.closed') }}</dt>
          <dd>{{ fmt.dateTime(status.closedAt) }}</dd>
        </div>
      </dl>
      <RouterLink to="/privacy" class="status__new">{{
        t('privacy.status.newRequest')
      }}</RouterLink>
    </div>
  </PublicLayout>
</template>

<style scoped>
.status {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  width: 100%;
  max-width: 720px;
  margin: 0 auto;
}

.status__title {
  font-family: var(--font-display);
  font-size: var(--font-size-4xl);
  font-weight: var(--font-weight-semibold);
}

.status__card {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  margin: 0;
  padding: var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.status__row {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: var(--space-1) var(--space-4);
}

.status__row dt {
  color: var(--color-text-2);
}

.status__row dd {
  margin: 0;
  font-weight: var(--font-weight-semibold);
}

.status__new {
  display: inline-flex;
  align-items: center;
  align-self: flex-start;
  min-height: 44px;
  color: var(--color-accent-fg);
}
</style>
