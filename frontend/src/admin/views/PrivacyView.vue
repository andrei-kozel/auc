<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'

import type {
  AdminParticipant,
  AdminPrivacyRequest,
  PrivacyExecute,
} from '@/shared/api/generated/dto'
import {
  ABadge,
  ABanner,
  AButton,
  ACard,
  ACheckbox,
  ASpinner,
  ATable,
  ATd,
  ATh,
  ATr,
} from '@/shared/ui'

import { adminApi } from '../api'
import ParticipantLookup from '../components/ParticipantLookup.vue'
import ReasonDialog from '../components/ReasonDialog.vue'
import { dateTime, errorText } from '../format'
import { useAdminStore } from '../store'

const props = defineProps<{ id: string }>()
const store = useAdminStore()

const request = ref<AdminPrivacyRequest>()
const candidates = ref<AdminParticipant[]>([])
const chosen = ref<Record<string, boolean>>({})
const error = ref('')
const notice = ref('')
const executeOpen = ref(false)
const rejectOpen = ref(false)
let loadSeq = 0

const scopeLocked = computed(() => {
  const r = request.value
  return !!r && r.kind === 'access' && r.status === 'done' && (r.scope?.length ?? 0) > 0
})

async function load() {
  const seq = ++loadSeq
  const targetId = props.id
  error.value = ''
  try {
    const r = await adminApi.get<AdminPrivacyRequest>(`/privacy-requests/${targetId}`)
    if (seq !== loadSeq || targetId !== props.id) return
    request.value = r
    candidates.value = r.candidates ?? []
    if (r.kind === 'access' && r.status === 'done' && (r.scope?.length ?? 0) > 0) {
      const saved = new Set(r.scope)
      chosen.value = Object.fromEntries(
        candidates.value.map((c) => [c.participantId, saved.has(c.participantId)]),
      )
    } else {
      // Preselect only verified Twitch identity matches; nickname suggestions require manual review.
      chosen.value = Object.fromEntries(
        candidates.value.map((c) => [c.participantId, !!c.identityMatch]),
      )
    }
  } catch (e) {
    if (seq !== loadSeq || targetId !== props.id) return
    error.value = errorText(e)
  }
}
watch(
  () => props.id,
  () => {
    request.value = undefined
    candidates.value = []
    chosen.value = {}
    notice.value = ''
    executeOpen.value = false
    rejectOpen.value = false
    void load()
  },
  { immediate: true },
)

function add(p: AdminParticipant) {
  if (scopeLocked.value) return
  if (!candidates.value.some((c) => c.participantId === p.participantId)) candidates.value.push(p)
  chosen.value[p.participantId] = true
}

const ids = computed(() => {
  if (scopeLocked.value && request.value?.scope) return request.value.scope
  return candidates.value.filter((c) => chosen.value[c.participantId]).map((c) => c.participantId)
})
const actionable = computed(() => {
  const r = request.value
  if (!r || r.redactedAt) return false
  return r.kind === 'erasure'
    ? r.status === 'open' || r.status === 'failed'
    : r.status === 'open' || r.status === 'done'
})

function askExecute() {
  if (ids.value.length > 0 && ids.value.length <= 200 && store.ensureFresh())
    executeOpen.value = true
}
async function execute(reason: string) {
  const body: PrivacyExecute = { participantIds: ids.value, reason }
  await adminApi.post(`/privacy-requests/${props.id}/execute`, body)
  notice.value = 'Erasure queued. The status turns done when the job has run.'
  await load()
}
async function reject(reason: string) {
  await adminApi.post(`/privacy-requests/${props.id}/reject`, { reason })
  await load()
}
const exporting = ref(false)
async function exportData() {
  if (ids.value.length === 0 || !store.ensureFresh()) return
  exporting.value = true
  error.value = ''
  try {
    await adminApi.download(
      `/privacy-requests/${props.id}/export?participantIds=${ids.value.join(',')}`,
      `privacy-export-${props.id}.json`,
    )
    notice.value = 'Export downloaded. Hand it over by the channel the requester chose.'
    await load()
  } catch (e) {
    error.value = errorText(e)
  } finally {
    exporting.value = false
  }
}
</script>

<template>
  <section class="request">
    <RouterLink to="/privacy">← Privacy requests</RouterLink>
    <ABanner v-if="error" tone="danger">{{ error }}</ABanner>
    <ABanner v-if="notice" tone="success">{{ notice }}</ABanner>
    <ASpinner v-if="!request && !error" label="Loading" />
    <template v-if="request">
      <header class="request__head">
        <h1 data-testid="truncation-check">
          {{ request.kind === 'erasure' ? 'Erasure' : 'Access' }} request
        </h1>
        <ABadge>{{ request.status }}</ABadge>
      </header>
      <ACard>
        <dl class="request__facts">
          <dt>Received</dt>
          <dd>{{ dateTime(request.createdAt) }}</dd>
          <dt>Twitch login</dt>
          <dd>
            {{
              request.twitchUserId ? `verified (Twitch id ${request.twitchUserId})` : 'not verified'
            }}
          </dd>
          <dt>Streamers named</dt>
          <dd>{{ request.handles.join(', ') || '—' }}</dd>
          <dt>Nicknames</dt>
          <dd>{{ request.nicknames.join(', ') || '—' }}</dd>
          <dt>Details</dt>
          <dd class="request__details">{{ request.details || '—' }}</dd>
          <template v-if="request.decidedBy">
            <dt>Decision</dt>
            <dd>{{ request.decisionReason }} ({{ dateTime(request.closedAt) }})</dd>
          </template>
          <template v-if="request.redactedAt">
            <dt>Redacted</dt>
            <dd>{{ dateTime(request.redactedAt) }}</dd>
          </template>
        </dl>
      </ACard>

      <ACard v-if="!request.redactedAt">
        <h2>Participants</h2>
        <p class="request__hint">
          A verified Twitch login covers that identity at every streamer; free-text names only at
          the streamers named, as judged by you.
        </p>
        <ATable caption="Candidates" hide-caption density="compact">
          <thead>
            <ATr>
              <ATh />
              <ATh>Streamer</ATh>
              <ATh>Source</ATh>
              <ATh>Match</ATh>
              <ATh>Nickname</ATh>
              <ATh align="end">Bids</ATh>
              <ATh>First</ATh>
              <ATh>Last</ATh>
            </ATr>
          </thead>
          <tbody>
            <ATr v-for="c in candidates" :key="c.participantId">
              <ATd>
                <ACheckbox
                  v-model="chosen[c.participantId]"
                  :disabled="scopeLocked"
                  :label="`Choose ${c.nickname} at @${c.handle}`"
                  :data-test="`choose-${c.participantId}`"
                />
              </ATd>
              <ATd>@{{ c.handle }}</ATd>
              <ATd>{{ c.source }}</ATd>
              <ATd>
                <ABadge size="sm" :tone="c.identityMatch ? 'accent' : 'neutral'">
                  {{ c.identityMatch ? 'verified' : 'nickname' }}
                </ABadge>
              </ATd>
              <ATd>{{ c.erased ? 'Anonymous (erased)' : c.nickname }}</ATd>
              <ATd numeric>{{ c.bids }}</ATd>
              <ATd muted>{{ dateTime(c.firstAt) }}</ATd>
              <ATd muted>{{ dateTime(c.lastAt) }}</ATd>
            </ATr>
            <ATr v-if="candidates.length === 0">
              <ATd muted :colspan="8">No suggestion; look participants up below.</ATd>
            </ATr>
          </tbody>
        </ATable>
        <details v-if="!scopeLocked" class="request__lookup">
          <summary>Find more participants</summary>
          <ParticipantLookup choose-label="Add" @choose="add" />
        </details>
      </ACard>

      <div v-if="actionable" class="request__actions">
        <AButton
          v-if="request.kind === 'erasure'"
          variant="danger-solid"
          :disabled="ids.length === 0 || ids.length > 200"
          data-test="execute"
          @click="askExecute"
        >
          Erase {{ ids.length }} participant(s)
        </AButton>
        <AButton
          v-else
          :disabled="ids.length === 0 || ids.length > 200"
          :loading="exporting"
          data-test="export"
          @click="exportData"
        >
          Download the export ({{ ids.length }})
        </AButton>
        <AButton
          v-if="request.status === 'open' || request.status === 'failed'"
          variant="ghost"
          @click="rejectOpen = true"
        >
          Reject
        </AButton>
      </div>
    </template>

    <ReasonDialog
      v-model:open="executeOpen"
      :title="`Erase ${ids.length} participant(s)`"
      description="Nicknames become Anonymous, messages are deleted. This cannot be undone."
      confirm-label="Erase"
      danger
      :run="execute"
    />
    <ReasonDialog
      v-model:open="rejectOpen"
      title="Reject the request"
      confirm-label="Reject"
      :run="reject"
    />
  </section>
</template>

<style scoped>
.request {
  display: grid;
  gap: var(--space-4);
}
.request__head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}
.request__facts {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: var(--space-1) var(--space-4);
  margin: 0;
}
.request__facts dt {
  color: var(--color-text-2);
}
.request__facts dd {
  margin: 0;
  overflow-wrap: anywhere;
}
.request__details {
  white-space: pre-wrap;
}
.request__hint {
  color: var(--color-text-2);
}
.request__lookup {
  margin-top: var(--space-3);
}
.request__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}
</style>
