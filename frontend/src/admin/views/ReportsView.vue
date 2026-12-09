<script setup lang="ts">
import { computed, ref, watch } from 'vue'

import type {
  AdminParticipant,
  AdminReport,
  AdminReportGroup,
  AdminReportGroups,
  ReportResolve,
} from '@/shared/api/generated/dto'
import {
  ABadge,
  ABanner,
  AButton,
  ACard,
  AModal,
  ASegmented,
  ASelect,
  ATable,
  ATd,
  ATh,
  ATr,
} from '@/shared/ui'

import { adminApi, query } from '../api'
import ParticipantLookup from '../components/ParticipantLookup.vue'
import ReasonDialog from '../components/ReasonDialog.vue'
import { dateTime, errorText } from '../format'
import { useAdminStore } from '../store'

type Status = 'open' | 'closed'
type Action = 'dismiss' | 'hide_lot_name' | 'hide_nickname' | 'block_streamer'

const store = useAdminStore()
const status = ref<Status>('open')
const groups = ref<AdminReportGroup[]>([])
const cursor = ref<string>()
const error = ref('')
const busy = ref(false)

async function load(more = false) {
  error.value = ''
  busy.value = true
  try {
    const page = await adminApi.get<AdminReportGroups>(
      '/reports' + query({ status: status.value, cursor: more ? cursor.value : undefined }),
    )
    groups.value = more ? [...groups.value, ...page.groups] : page.groups
    cursor.value = page.nextCursor
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
watch(status, () => void load(), { immediate: true })

function target(g: AdminReportGroup): string {
  const parts = [g.targetKind]
  if (g.lotNumber !== undefined) parts.push(`lot #${g.lotNumber}`)
  if (g.targetText) parts.push(`“${g.targetText}”`)
  return parts.join(' · ')
}

// One report, with its message collapsed until Reveal (a second, audited call).
const report = ref<AdminReport>()
const reportOpen = ref(false)
async function openReport(id: string, reveal = false) {
  try {
    report.value = await adminApi.get<AdminReport>(
      `/reports/${id}` + query({ reveal: reveal ? '1' : undefined }),
    )
    reportOpen.value = true
  } catch (e) {
    error.value = errorText(e)
  }
}

// Resolving a group.
const resolving = ref<AdminReportGroup>()
const action = ref<Action>('dismiss')
const participant = ref<AdminParticipant>()
const resolveOpen = ref(false)
const reasonOpen = ref(false)
const actions = computed(() => {
  const g = resolving.value
  const list: { value: Action; label: string; disabled?: boolean }[] = [
    { value: 'dismiss', label: 'Dismiss' },
    {
      value: 'hide_lot_name',
      label: 'Hide the lot name publicly',
      disabled: g?.lotNumber === undefined,
    },
    { value: 'hide_nickname', label: 'Hide a nickname publicly', disabled: !g?.handle },
    { value: 'block_streamer', label: 'Block the streamer', disabled: !g?.handle },
  ]
  return list
})
function askResolve(g: AdminReportGroup) {
  resolving.value = g
  action.value = 'dismiss'
  participant.value = undefined
  resolveOpen.value = true
}
function next() {
  if (action.value === 'hide_nickname' && !participant.value) return
  if (action.value === 'block_streamer' && !store.ensureFresh()) return
  resolveOpen.value = false
  reasonOpen.value = true
}
async function resolve(reason: string) {
  if (!resolving.value) return
  const body: ReportResolve = { ids: resolving.value.reportIds, action: action.value, reason }
  if (action.value === 'hide_nickname' && participant.value)
    body.participantId = participant.value.participantId
  await adminApi.post('/reports/resolve', body)
  await load()
}
</script>

<template>
  <section class="reports">
    <header class="reports__head">
      <h1>Reports</h1>
      <ASegmented
        v-model="status"
        label="Status"
        :options="[
          { value: 'open', label: 'Open' },
          { value: 'closed', label: 'Closed' },
        ]"
      />
    </header>
    <ABanner v-if="error" tone="danger">{{ error }}</ABanner>
    <ATable caption="Report groups" hide-caption>
      <thead>
        <ATr>
          <ATh>Streamer</ATh>
          <ATh>Target</ATh>
          <ATh align="end">Reports</ATh>
          <ATh>Categories</ATh>
          <ATh>First</ATh>
          <ATh>Last</ATh>
          <ATh />
        </ATr>
      </thead>
      <tbody>
        <ATr v-for="g in groups" :key="g.key">
          <ATd>{{ g.handle ? '@' + g.handle : '—' }}</ATd>
          <ATd>{{ target(g) }}</ATd>
          <ATd numeric>{{ g.count }}</ATd>
          <ATd>
            <ABadge v-for="(n, c) in g.categories" :key="c" size="sm">{{ c }} {{ n }}</ABadge>
          </ATd>
          <ATd muted>{{ dateTime(g.firstAt) }}</ATd>
          <ATd muted>{{ dateTime(g.lastAt) }}</ATd>
          <ATd align="end" class="reports__actions">
            <AButton size="sm" variant="ghost" @click="openReport(g.reportIds[0] ?? '')"
              >View</AButton
            >
            <AButton v-if="status === 'open'" size="sm" variant="secondary" @click="askResolve(g)">
              Resolve
            </AButton>
          </ATd>
        </ATr>
        <ATr v-if="!busy && groups.length === 0">
          <ATd muted>Nothing here.</ATd>
        </ATr>
      </tbody>
    </ATable>
    <AButton v-if="cursor" variant="secondary" :loading="busy" @click="load(true)">More</AButton>

    <AModal v-model:open="reportOpen" title="Report" size="md">
      <dl v-if="report" class="reports__facts">
        <dt>Streamer</dt>
        <dd>{{ report.handle ? '@' + report.handle : '—' }}</dd>
        <dt>Target</dt>
        <dd>
          {{ report.targetKind }} {{ report.lotNumber !== undefined ? '#' + report.lotNumber : '' }}
          {{ report.targetText ?? '' }}
        </dd>
        <dt>Category</dt>
        <dd>{{ report.category }}</dd>
        <dt>Received</dt>
        <dd>{{ dateTime(report.createdAt) }}</dd>
        <dt>Status</dt>
        <dd>{{ report.status }} {{ report.resolution ?? '' }}</dd>
        <dt>Message</dt>
        <dd>
          <span v-if="report.message !== undefined" class="reports__message">{{
            report.message
          }}</span>
          <AButton
            v-else-if="report.hasMessage"
            size="sm"
            variant="secondary"
            @click="openReport(report.id, true)"
          >
            Reveal (audited)
          </AButton>
          <span v-else>—</span>
        </dd>
      </dl>
    </AModal>

    <AModal v-model:open="resolveOpen" title="Resolve the reports" size="lg">
      <div v-if="resolving" class="reports__resolve">
        <p>
          {{ resolving.count }} report(s) about {{ target(resolving) }} at @{{ resolving.handle }}.
        </p>
        <ASelect v-model="action" label="Action" :options="actions" />
        <ACard v-if="action === 'hide_nickname'">
          <p v-if="participant">
            Chosen: @{{ participant.handle }} · {{ participant.source }} ·
            {{ participant.nickname }}
          </p>
          <ParticipantLookup :handle="resolving.handle" @choose="participant = $event" />
        </ACard>
      </div>
      <template #footer>
        <AButton variant="ghost" @click="resolveOpen = false">Cancel</AButton>
        <AButton :disabled="action === 'hide_nickname' && !participant" @click="next">Next</AButton>
      </template>
    </AModal>
    <ReasonDialog
      v-model:open="reasonOpen"
      title="Why?"
      :confirm-label="action === 'dismiss' ? 'Dismiss' : 'Resolve'"
      :danger="action === 'block_streamer'"
      :run="resolve"
    />
  </section>
</template>

<style scoped>
.reports {
  display: grid;
  gap: var(--space-4);
}
.reports__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}
.reports__actions {
  white-space: nowrap;
}
.reports__facts {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: var(--space-1) var(--space-4);
  margin: 0;
}
.reports__facts dd {
  margin: 0;
  overflow-wrap: anywhere;
}
.reports__message {
  white-space: pre-wrap;
}
.reports__resolve {
  display: grid;
  gap: var(--space-3);
}
</style>
