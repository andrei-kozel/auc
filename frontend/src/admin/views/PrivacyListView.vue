<script setup lang="ts">
import { ref, watch } from 'vue'
import { RouterLink } from 'vue-router'

import type { AdminPrivacyRequest, AdminPrivacyRequests } from '@/shared/api/generated/dto'
import { ABadge, ABanner, AButton, ASelect, ATable, ATd, ATh, ATr } from '@/shared/ui'

import { adminApi, query } from '../api'
import { dateTime, errorText } from '../format'

type Filter = '' | 'open' | 'running' | 'failed' | 'done' | 'rejected'

const status = ref<Filter>('')
const items = ref<AdminPrivacyRequest[]>([])
const cursor = ref<string>()
const error = ref('')
const busy = ref(false)
const options: { value: Filter; label: string }[] = [
  { value: '', label: 'To do (open, running, failed)' },
  { value: 'open', label: 'Open' },
  { value: 'running', label: 'Running' },
  { value: 'failed', label: 'Failed' },
  { value: 'done', label: 'Done' },
  { value: 'rejected', label: 'Rejected' },
]

async function load(more = false) {
  error.value = ''
  busy.value = true
  try {
    const page = await adminApi.get<AdminPrivacyRequests>(
      '/privacy-requests' +
        query({ status: status.value, cursor: more ? cursor.value : undefined }),
    )
    items.value = more ? [...items.value, ...page.items] : page.items
    cursor.value = page.nextCursor
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
watch(status, () => void load(), { immediate: true })

const tones: Record<string, 'neutral' | 'info' | 'success' | 'danger' | 'warning'> = {
  open: 'info',
  running: 'warning',
  failed: 'danger',
  done: 'success',
  rejected: 'neutral',
}
</script>

<template>
  <section class="privacy">
    <header class="privacy__head">
      <h1 data-testid="truncation-check">Privacy requests</h1>
      <ASelect v-model="status" label="Status" hide-label :options="options" size="sm" />
    </header>
    <ABanner v-if="error" tone="danger">{{ error }}</ABanner>
    <ATable caption="Privacy requests" hide-caption>
      <thead>
        <ATr>
          <ATh>Received</ATh>
          <ATh>Kind</ATh>
          <ATh>Status</ATh>
          <ATh>Handles</ATh>
          <ATh>Twitch login</ATh>
          <ATh>Closed</ATh>
        </ATr>
      </thead>
      <tbody>
        <ATr v-for="r in items" :key="r.id">
          <ATd>
            <RouterLink :to="`/privacy/${r.id}`">{{ dateTime(r.createdAt) }}</RouterLink>
          </ATd>
          <ATd>{{ r.kind }}</ATd>
          <ATd>
            <ABadge :tone="tones[r.status] ?? 'neutral'">{{ r.status }}</ABadge>
          </ATd>
          <ATd>{{ r.redactedAt ? '(redacted)' : r.handles.join(', ') }}</ATd>
          <ATd>{{ r.twitchUserId ? 'verified' : '—' }}</ATd>
          <ATd muted>{{ dateTime(r.closedAt) }}</ATd>
        </ATr>
        <ATr v-if="!busy && items.length === 0">
          <ATd muted :colspan="6">Nothing here.</ATd>
        </ATr>
      </tbody>
    </ATable>
    <AButton v-if="cursor" variant="secondary" :loading="busy" @click="load(true)">More</AButton>
  </section>
</template>

<style scoped>
.privacy {
  display: grid;
  gap: var(--space-4);
}
.privacy__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}
</style>
