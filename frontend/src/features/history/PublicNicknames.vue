<script setup lang="ts">
import { computed, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABadge, ABanner, AButton, ASkeleton, useToast } from '@/shared/ui'
import type { Lot } from '@/shared/api/contract'
import type { PublicRedaction } from '@/shared/api/generated/dto'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { publicPageApi } from '@/features/settings/publicPageApi'

/**
 * `/history/:id` (M5-04): "Hide this nickname publicly" for the people who bid in this auction.
 * A hidden nickname disappears from every public page of the streamer (contributors, rankings,
 * nickname search); the streamer's own views are unchanged (V8). Loaded when opened.
 */
const props = defineProps<{ lots: Lot[] }>()

const { t } = useI18n()
const toast = useToast()

const people = computed(() => {
  const seen = new Map<string, string>()
  for (const lot of props.lots)
    for (const bid of lot.bids)
      // The streamer's and moderators' own bids are never shown publicly (PD5-10).
      if (!bid.staff && !seen.has(bid.participantId)) seen.set(bid.participantId, bid.nickname)
  return [...seen]
    .map(([participantId, nickname]) => ({ participantId, nickname }))
    .sort((a, b) => a.nickname.localeCompare(b.nickname))
})

const redactions = shallowRef<PublicRedaction[]>([])
const status = ref<'idle' | 'loading' | 'ready' | 'error'>('idle')
const busy = ref<string | null>(null)

const byParticipant = computed(
  () =>
    new Map(
      redactions.value
        .filter((r) => r.kind === 'participant' && r.participantId)
        .map((r) => [r.participantId as string, r]),
    ),
)

async function load() {
  status.value = 'loading'
  try {
    redactions.value = (await publicPageApi.redactions()).items ?? []
    status.value = 'ready'
  } catch {
    status.value = 'error'
  }
}

function onToggle(event: Event) {
  if ((event.target as HTMLDetailsElement).open && status.value === 'idle') void load()
}

async function hide(participantId: string) {
  if (busy.value) return
  busy.value = participantId
  try {
    const created = await publicPageApi.hideNickname(participantId)
    redactions.value = [...redactions.value, created]
    toast.show({ message: t('history.nicknames.hidden'), tone: 'success' })
  } catch (error) {
    toast.show({
      message: `${t('history.nicknames.failed')} ${apiErrorMessage(error, t)}`,
      tone: 'danger',
    })
  } finally {
    busy.value = null
  }
}

async function show(redaction: PublicRedaction) {
  if (busy.value) return
  busy.value = redaction.participantId ?? redaction.id
  try {
    await publicPageApi.unhide(redaction.id)
    redactions.value = redactions.value.filter((r) => r.id !== redaction.id)
    toast.show({ message: t('history.nicknames.shown'), tone: 'success' })
  } catch (error) {
    toast.show({
      message: `${t('history.nicknames.failed')} ${apiErrorMessage(error, t)}`,
      tone: 'danger',
    })
  } finally {
    busy.value = null
  }
}
</script>

<template>
  <details v-if="people.length" class="nicknames" data-test="public-nicknames" @toggle="onToggle">
    <summary class="nicknames__summary">
      {{ t('history.nicknames.title', { n: people.length }, people.length) }}
    </summary>
    <p class="nicknames__lead">{{ t('history.nicknames.lead') }}</p>
    <div v-if="status === 'loading'" class="nicknames__list" aria-busy="true" role="status">
      <ASkeleton v-for="n in 3" :key="n" shape="block" height="40px" />
    </div>
    <ABanner v-else-if="status === 'error'" tone="danger" compact>
      {{ t('history.nicknames.loadFailed') }}
      <template #actions>
        <AButton variant="secondary" size="sm" @click="load">{{ t('common.retry') }}</AButton>
      </template>
    </ABanner>
    <ul v-else-if="status === 'ready'" class="nicknames__list">
      <li
        v-for="person in people"
        :key="person.participantId"
        class="nicknames__row"
        data-test="public-nickname"
      >
        <span class="nicknames__name">{{ person.nickname }}</span>
        <template v-if="byParticipant.get(person.participantId)">
          <ABadge
            v-if="byParticipant.get(person.participantId)?.byAdmin"
            tone="warning"
            size="sm"
            >{{ t('publicPage.byAdmin') }}</ABadge
          >
          <AButton
            v-else
            variant="ghost"
            size="sm"
            :loading="busy === person.participantId"
            data-test="nickname-show"
            @click="show(byParticipant.get(person.participantId)!)"
            >{{ t('history.nicknames.show') }}</AButton
          >
        </template>
        <AButton
          v-else
          variant="secondary"
          size="sm"
          :loading="busy === person.participantId"
          data-test="nickname-hide"
          @click="hide(person.participantId)"
          >{{ t('history.nicknames.hide') }}</AButton
        >
      </li>
    </ul>
  </details>
</template>

<style scoped>
.nicknames {
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.nicknames__summary {
  min-height: var(--control-height-sm);
  font-weight: var(--font-weight-medium);
  cursor: pointer;
}

.nicknames__lead {
  margin: var(--space-2) 0;
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.nicknames__list {
  display: flex;
  flex-direction: column;
  margin: 0;
  padding: 0;
  list-style: none;
}

.nicknames__row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-3);
  min-height: var(--control-height-md);
  padding: var(--space-1) 0;
  border-top: var(--border-width) solid var(--color-border);
}

.nicknames__name {
  flex: 1 1 160px;
  min-width: 0;
  overflow-wrap: anywhere;
}
</style>
