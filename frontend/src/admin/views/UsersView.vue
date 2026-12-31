<script setup lang="ts">
import { ref } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'

import type { AdminUserList, AdminUserRow } from '@/shared/api/generated/dto'
import { ABadge, ABanner, AButton, AInput, ATable, ATd, ATh, ATr } from '@/shared/ui'

import { adminApi, query } from '../api'
import { dateTime, errorText } from '../format'

const route = useRoute()
const router = useRouter()
const q = ref(typeof route.query['q'] === 'string' ? route.query['q'] : '')
const items = ref<AdminUserRow[]>()
const error = ref('')
const busy = ref(false)

async function search() {
  const term = q.value.trim()
  if (!term) return
  error.value = ''
  busy.value = true
  void router.replace({ query: { q: term } })
  try {
    items.value = (await adminApi.get<AdminUserList>('/users' + query({ q: term }))).items
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}

if (q.value) void search()
</script>

<template>
  <section class="users">
    <h1 data-testid="truncation-check">Users</h1>
    <form class="users__form" @submit.prevent="search">
      <AInput
        v-model="q"
        label="Handle (exact or prefix of 3+), Twitch login or id, user id"
        icon-start="search"
        type="search"
      />
      <AButton type="submit" :loading="busy">Search</AButton>
    </form>
    <ABanner v-if="error" tone="danger">{{ error }}</ABanner>
    <ATable v-if="items" caption="Users" hide-caption>
      <thead>
        <ATr>
          <ATh>Handle</ATh>
          <ATh>Name</ATh>
          <ATh>Twitch id</ATh>
          <ATh>Plan</ATh>
          <ATh>Created</ATh>
          <ATh>State</ATh>
        </ATr>
      </thead>
      <tbody>
        <ATr v-for="u in items" :key="u.id">
          <ATd>
            <RouterLink :to="`/users/${u.id}`">{{ u.handle ? '@' + u.handle : u.id }}</RouterLink>
          </ATd>
          <ATd>{{ u.displayName }}</ATd>
          <ATd muted>{{ u.twitchId ?? '—' }}</ATd>
          <ATd>{{ u.plan.plan }} ({{ u.plan.source }})</ATd>
          <ATd muted>{{ dateTime(u.createdAt) }}</ATd>
          <ATd>
            <ABadge v-if="u.blockedAt" tone="danger">blocked</ABadge>
            <ABadge v-if="u.role === 'admin'" tone="accent">admin</ABadge>
          </ATd>
        </ATr>
        <ATr v-if="items.length === 0">
          <ATd muted :colspan="6">No user found.</ATd>
        </ATr>
      </tbody>
    </ATable>
  </section>
</template>

<style scoped>
.users {
  display: grid;
  gap: var(--space-4);
}
.users__form {
  display: flex;
  gap: var(--space-2);
  align-items: end;
}
.users__form > :first-child {
  flex: 1;
}
</style>
