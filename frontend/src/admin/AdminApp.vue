<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { RouterLink, RouterView, useRoute } from 'vue-router'

import { ABanner, AButton, AEmptyState, ASpinner } from '@/shared/ui'

import { loginUrl } from './api'
import { useAdminStore } from './store'

const store = useAdminStore()
const route = useRoute()

const loginErrors: Record<string, string> = {
  not_admin: 'This Twitch account is not an admin (or it is blocked).',
}
const loginError = computed(() => {
  const code = route.query['error']
  if (typeof code !== 'string' || !code) return ''
  return loginErrors[code] ?? `Login failed (${code}).`
})
const loginHref = computed(() => loginUrl(route.query['error'] ? '/' : route.fullPath))

const nav = [
  { to: '/users', label: 'Users' },
  { to: '/reports', label: 'Reports' },
  { to: '/privacy', label: 'Privacy' },
  { to: '/features', label: 'Features' },
  { to: '/audit', label: 'Audit log' },
]

onMounted(() => void store.load())
</script>

<template>
  <div class="admin">
    <header class="admin__bar">
      <RouterLink to="/" class="admin__title">auc admin</RouterLink>
      <nav v-if="store.state === 'ready'" class="admin__nav" aria-label="Admin">
        <RouterLink v-for="item in nav" :key="item.to" :to="item.to" class="admin__link">
          {{ item.label }}
        </RouterLink>
      </nav>
      <div v-if="store.state === 'ready'" class="admin__me">
        <span>{{ store.name }}</span>
        <AButton size="sm" variant="ghost" @click="store.logout()">Log out</AButton>
      </div>
    </header>

    <main class="admin__main">
      <ASpinner v-if="store.state === 'loading'" label="Loading" />
      <div v-else-if="store.state === 'signedOut'" class="admin__login">
        <ABanner v-if="loginError" tone="danger">{{ loginError }}</ABanner>
        <AEmptyState title="Admin login" description="Log in with an admin's Twitch account." />
        <AButton :href="loginHref">Log in with Twitch</AButton>
      </div>
      <div v-else-if="store.state === 'error'" class="admin__login">
        <ABanner tone="danger">The admin API is not reachable.</ABanner>
        <AButton variant="secondary" @click="store.load()">Try again</AButton>
      </div>
      <RouterView v-else />
    </main>
  </div>
</template>

<style scoped>
.admin {
  min-height: 100vh;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  grid-template-rows: auto 1fr;
}
.admin__bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0 var(--space-4);
  padding: var(--space-3) var(--space-5);
  border-bottom: 1px solid var(--color-border);
  background: var(--color-surface);
}
.admin__title {
  display: inline-flex;
  align-items: center;
  min-height: var(--control-height-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--color-text);
  text-decoration: none;
}
.admin__nav {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-3);
}
.admin__link {
  display: inline-flex;
  align-items: center;
  min-height: var(--control-height-xs);
  color: var(--color-text-2);
  text-decoration: none;
}
.admin__link.router-link-active {
  color: var(--color-text);
  text-decoration: underline;
}
.admin__me {
  margin-left: auto;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  color: var(--color-text-2);
  overflow-wrap: anywhere;
}
.admin__main {
  padding: var(--space-5);
  max-width: 1200px;
  width: 100%;
  margin: 0 auto;
}
/* A long name or id wraps instead of widening the page. */
.admin__main > :deep(section) {
  grid-template-columns: minmax(0, 1fr);
  min-width: 0;
}
.admin__main :deep(:is(h1, h2, li)) {
  overflow-wrap: anywhere;
}
/* Links that stand alone, in tables above all, are easier to hit than their line of text. */
.admin__main :deep(:is(section, td, li) > a) {
  display: inline-flex;
  align-items: center;
  min-height: var(--control-height-xs);
}
/* Touch screens: the plain text links become full-size targets. */
@media (pointer: coarse) {
  .admin__title,
  .admin__link,
  .admin__main :deep(:is(section, td, li) > a) {
    display: inline-flex;
    align-items: center;
    min-height: var(--touch-target-min);
  }
  .admin__main :deep(summary) {
    padding-block: var(--space-3);
  }
}
/* Phones: the name and Log out stay beside the title; the menu is one row that slides. */
@media (max-width: 767px) {
  .admin__bar {
    padding: var(--space-1) var(--space-4) 0;
  }
  .admin__nav {
    order: 1;
    flex: 1 0 100%;
    flex-wrap: nowrap;
    gap: var(--space-2);
    position: relative;
    overflow-x: auto;
    scrollbar-width: none;
    white-space: nowrap;
  }
}
.admin__login {
  display: grid;
  gap: var(--space-4);
  justify-items: center;
  max-width: 480px;
  margin: var(--space-10) auto;
}
</style>
