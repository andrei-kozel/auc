<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'

import type { AdminUser, PlanOverride, PlanOverrideCreate } from '@/shared/api/generated/dto'
import {
  ABadge,
  ABanner,
  AButton,
  ACard,
  AInput,
  ASelect,
  ASpinner,
  ATable,
  ATd,
  ATh,
  ATr,
} from '@/shared/ui'

import { adminApi } from '../api'
import ReasonDialog from '../components/ReasonDialog.vue'
import { dateTime, errorText, overrideState, parseDateTime } from '../format'
import { useAdminStore } from '../store'

const props = defineProps<{ id: string }>()
const store = useAdminStore()

const user = ref<AdminUser>()
const error = ref('')
let loadSeq = 0

// Plan override form.
const kind = ref<'grant' | 'trial'>('grant')
const plan = ref<'pro' | 'free'>('pro')
const expiresAt = ref('')
const expiresError = ref('')
const planOpen = ref(false)
const kindOptions = [
  { value: 'grant' as const, label: 'Grant' },
  { value: 'trial' as const, label: 'Trial (pro, needs an end)' },
]
const planOptions = [
  { value: 'pro' as const, label: 'Pro' },
  { value: 'free' as const, label: 'Free' },
]

const revoking = ref<PlanOverride>()
const revokeOpen = ref(false)
const blockOpen = ref(false)

const ready = computed(() => !!user.value && user.value.id === props.id)
const blocked = computed(() => !!user.value?.blockedAt)

async function load() {
  const seq = ++loadSeq
  const targetId = props.id
  error.value = ''
  try {
    const loaded = await adminApi.get<AdminUser>(`/users/${targetId}`)
    if (seq !== loadSeq || targetId !== props.id) return
    user.value = loaded
  } catch (e) {
    if (seq !== loadSeq || targetId !== props.id) return
    error.value = errorText(e)
  }
}

watch(
  () => props.id,
  () => {
    user.value = undefined
    error.value = ''
    kind.value = 'grant'
    plan.value = 'pro'
    expiresAt.value = ''
    planOpen.value = false
    revoking.value = undefined
    revokeOpen.value = false
    blockOpen.value = false
    void load()
  },
  { immediate: true },
)

function askGrant() {
  if (!ready.value) return
  if (expiresAt.value.trim() && !parseDateTime(expiresAt.value)) {
    expiresError.value = 'Enter a date and time like 2026-12-31T23:59, or leave it empty.'
    return
  }
  planOpen.value = true
}
watch(expiresAt, () => (expiresError.value = ''))

async function grantPlan(reason: string) {
  if (!ready.value || !user.value) return
  const targetId = user.value.id
  const body: PlanOverrideCreate = { kind: kind.value, plan: plan.value, reason }
  const ends = parseDateTime(expiresAt.value)
  if (ends) body.expiresAt = ends
  await adminApi.post(`/users/${targetId}/plan`, body)
  await load()
}

function askRevoke(o: PlanOverride) {
  if (!ready.value) return
  revoking.value = o
  revokeOpen.value = true
}
async function revoke(reason: string) {
  if (!ready.value || !revoking.value) return
  await adminApi.post(`/plan-overrides/${revoking.value.id}/revoke`, { reason })
  await load()
}

function askBlock() {
  if (ready.value && store.ensureFresh()) blockOpen.value = true
}
async function block(reason: string) {
  if (!ready.value || !user.value) return
  const targetId = user.value.id
  await adminApi.post(`/users/${targetId}/${blocked.value ? 'unblock' : 'block'}`, { reason })
  await load()
}
</script>

<template>
  <section class="user">
    <RouterLink to="/users">← Users</RouterLink>
    <ABanner v-if="error" tone="danger">{{ error }}</ABanner>
    <ASpinner v-else-if="!user" label="Loading" />
    <template v-else>
      <header class="user__head">
        <h1 data-testid="truncation-check">
          {{ user.handle ? '@' + user.handle : user.displayName }}
        </h1>
        <ABadge v-if="user.role === 'admin'" tone="accent">admin</ABadge>
        <ABadge v-if="user.blockedAt" tone="danger">blocked {{ dateTime(user.blockedAt) }}</ABadge>
        <AButton
          class="user__block"
          :variant="blocked ? 'secondary' : 'danger'"
          :disabled="!ready"
          @click="askBlock"
        >
          {{ blocked ? 'Unblock' : 'Block' }}
        </AButton>
      </header>
      <ABanner v-if="user.blockedReason" tone="warning">Blocked: {{ user.blockedReason }}</ABanner>

      <div class="user__grid">
        <ACard>
          <h2>Account</h2>
          <dl class="user__facts">
            <dt>User id</dt>
            <dd>{{ user.id }}</dd>
            <dt>Name</dt>
            <dd>{{ user.displayName }}</dd>
            <dt>Created</dt>
            <dd>{{ dateTime(user.createdAt) }}</dd>
            <dt>Sessions</dt>
            <dd>app {{ user.sessions.app }}, admin {{ user.sessions.admin }}</dd>
            <dt>Live auction</dt>
            <dd>{{ user.liveAuctionId ?? '—' }}</dd>
            <dt>Ended auctions</dt>
            <dd>{{ user.endedAuctions }}</dd>
            <dt>Reports</dt>
            <dd>{{ user.reports.open }} open of {{ user.reports.total }}</dd>
            <dt>Integrations</dt>
            <dd>
              <span v-for="i in user.integrations" :key="i.provider"
                >{{ i.provider }}: {{ i.status }}
              </span>
              <span v-if="user.integrations.length === 0">—</span>
            </dd>
          </dl>
        </ACard>
        <ACard>
          <h2>Logins</h2>
          <ul class="user__list">
            <li v-for="l in user.logins" :key="l.provider + l.providerUserId">
              {{ l.provider }} {{ l.providerUserId }} ({{ l.displayName }}), last
              {{ dateTime(l.lastLoginAt) }}
            </li>
          </ul>
          <h2>Moderates</h2>
          <ul class="user__list">
            <li v-for="m in user.moderatorOf" :key="m.id">
              <RouterLink :to="`/users/${m.id}`">{{
                m.handle ? '@' + m.handle : m.displayName
              }}</RouterLink>
            </li>
            <li v-if="user.moderatorOf.length === 0">—</li>
          </ul>
          <h2>Moderators</h2>
          <ul class="user__list">
            <li v-for="m in user.moderators" :key="m.id">
              <RouterLink :to="`/users/${m.id}`">{{
                m.handle ? '@' + m.handle : m.displayName
              }}</RouterLink>
            </li>
            <li v-if="user.moderators.length === 0">—</li>
          </ul>
        </ACard>
      </div>

      <ACard>
        <h2>Plan: {{ user.plan.plan }} ({{ user.plan.source }})</h2>
        <p v-if="user.plan.until">Until {{ dateTime(user.plan.until) }}</p>
        <form class="user__plan" @submit.prevent="askGrant">
          <ASelect v-model="kind" label="Kind" :options="kindOptions" size="sm" />
          <ASelect v-model="plan" label="Plan" :options="planOptions" size="sm" />
          <AInput
            v-model="expiresAt"
            :error="expiresError || undefined"
            data-test="plan-ends"
            label="Ends (optional for a grant)"
            type="text"
            placeholder="2026-12-31T23:59"
            size="sm"
          />
          <AButton type="submit" size="sm" :disabled="!ready">Add override</AButton>
        </form>
        <ATable caption="Overrides" density="compact">
          <thead>
            <ATr>
              <ATh>Kind</ATh>
              <ATh>Plan</ATh>
              <ATh>From</ATh>
              <ATh>Until</ATh>
              <ATh>Reason</ATh>
              <ATh>State</ATh>
              <ATh />
            </ATr>
          </thead>
          <tbody>
            <ATr v-for="o in user.overrides" :key="o.id">
              <ATd>{{ o.kind }}</ATd>
              <ATd>{{ o.plan }}</ATd>
              <ATd muted>{{ dateTime(o.startsAt) }}</ATd>
              <ATd muted>{{ dateTime(o.expiresAt) }}</ATd>
              <ATd>{{ o.reason }}</ATd>
              <ATd>{{ overrideState(o) }}</ATd>
              <ATd align="end">
                <AButton
                  v-if="overrideState(o) === 'active'"
                  size="sm"
                  variant="ghost"
                  :disabled="!ready"
                  @click="askRevoke(o)"
                  >Revoke</AButton
                >
              </ATd>
            </ATr>
            <ATr v-if="user.overrides.length === 0">
              <ATd muted :colspan="7">No overrides.</ATd>
            </ATr>
          </tbody>
        </ATable>
      </ACard>
    </template>

    <ReasonDialog
      v-model:open="planOpen"
      :title="`Add a ${kind} of ${plan}`"
      confirm-label="Add"
      :run="grantPlan"
    />
    <ReasonDialog
      v-model:open="revokeOpen"
      title="Revoke the override"
      confirm-label="Revoke"
      danger
      :run="revoke"
    />
    <ReasonDialog
      v-model:open="blockOpen"
      :title="blocked ? 'Unblock this user' : 'Block this user'"
      :description="
        blocked
          ? 'Login works again; listening stays off until the streamer turns it on.'
          : 'Ends every session and socket, freezes the live auction, turns listening off.'
      "
      :confirm-label="blocked ? 'Unblock' : 'Block'"
      :danger="!blocked"
      :run="block"
    />
  </section>
</template>

<style scoped>
.user {
  display: grid;
  gap: var(--space-4);
}
.user__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-3);
}
.user__block {
  margin-left: auto;
}
.user__grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 320px), 1fr));
  gap: var(--space-4);
}
.user__facts {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: var(--space-1) var(--space-4);
  margin: 0;
}
.user__facts dt {
  color: var(--color-text-2);
}
.user__facts dd {
  margin: 0;
  overflow-wrap: anywhere;
}
.user__list {
  margin: 0 0 var(--space-3);
  padding-left: var(--space-4);
}
.user__plan {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  align-items: end;
  margin-bottom: var(--space-3);
}
</style>
