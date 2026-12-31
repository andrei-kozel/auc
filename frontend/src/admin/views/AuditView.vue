<script setup lang="ts">
import { ref } from 'vue'

import type { AuditList, AuditRow } from '@/shared/api/generated/dto'
import { ABanner, AButton, AInput, ATable, ATd, ATh, ATr } from '@/shared/ui'

import { adminApi, query } from '../api'
import { dateTime, errorText, shortId } from '../format'

const admin = ref('')
const targetKind = ref('')
const targetId = ref('')
const items = ref<AuditRow[]>([])
const cursor = ref<string>()
const error = ref('')
const busy = ref(false)

async function load(more = false) {
  error.value = ''
  busy.value = true
  try {
    const page = await adminApi.get<AuditList>(
      '/audit' +
        query({
          admin: admin.value.trim(),
          targetKind: targetKind.value.trim(),
          targetId: targetId.value.trim(),
          cursor: more ? cursor.value : undefined,
        }),
    )
    items.value = more ? [...items.value, ...page.items] : page.items
    cursor.value = page.nextCursor
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
void load()

function summary(row: AuditRow): string {
  const s = JSON.stringify(row.summary ?? {})
  return s === '{}' ? '' : s
}
</script>

<template>
  <section class="audit">
    <h1 data-testid="truncation-check">Audit log</h1>
    <form class="audit__filters" @submit.prevent="load()">
      <AInput v-model="admin" label="Admin user id" size="sm" />
      <AInput
        v-model="targetKind"
        label="Target kind"
        placeholder="user, report, privacy_request…"
        size="sm"
      />
      <AInput v-model="targetId" label="Target id" size="sm" />
      <AButton type="submit" size="sm" :loading="busy">Filter</AButton>
    </form>
    <ABanner v-if="error" tone="danger">{{ error }}</ABanner>
    <ATable caption="Audit rows" hide-caption density="compact" min-width="900px">
      <thead>
        <ATr>
          <ATh>When</ATh>
          <ATh>Admin</ATh>
          <ATh>Action</ATh>
          <ATh>Target</ATh>
          <ATh>Reason</ATh>
          <ATh>Summary</ATh>
        </ATr>
      </thead>
      <tbody>
        <ATr v-for="row in items" :key="row.id">
          <ATd muted>{{ dateTime(row.at) }}</ATd>
          <ATd :title="row.adminId">{{ row.adminId ? shortId(row.adminId) : 'CLI' }}</ATd>
          <ATd>{{ row.action }}</ATd>
          <ATd :title="row.targetId">{{ row.targetKind }} {{ shortId(row.targetId) }}</ATd>
          <ATd>{{ row.reason }}</ATd>
          <ATd muted class="audit__summary">{{ summary(row) }}</ATd>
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
.audit {
  display: grid;
  gap: var(--space-4);
}
.audit__filters {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  align-items: end;
}
.audit__filters > :not(:last-child) {
  flex: 1 1 200px;
}
.audit__summary {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  overflow-wrap: anywhere;
}
</style>
