<script setup lang="ts">
import { RouterLink } from 'vue-router'

import { ACard } from '@/shared/ui'

import { useAdminStore } from '../store'

const store = useAdminStore()

const sections = [
  { to: '/users', title: 'Users', text: 'Look up accounts, change plans and trials, block.' },
  { to: '/reports', title: 'Reports', text: 'The open report queue, grouped by target.' },
  { to: '/privacy', title: 'Privacy requests', text: 'Erasure and access requests.' },
  { to: '/features', title: 'Features', text: 'Switch AI checks on or off, import titles.' },
  { to: '/audit', title: 'Audit log', text: 'Every admin write and personal-data read.' },
]
</script>

<template>
  <section class="home">
    <h1 data-testid="truncation-check">Signed in as {{ store.name }}</h1>
    <p class="home__note">
      Every page that shows personal data is written to the audit log. Destructive actions ask for a
      reason and a login younger than 10 minutes.
    </p>
    <div class="home__grid">
      <RouterLink v-for="s in sections" :key="s.to" :to="s.to" class="home__link">
        <ACard>
          <h2>{{ s.title }}</h2>
          <p>{{ s.text }}</p>
        </ACard>
      </RouterLink>
    </div>
  </section>
</template>

<style scoped>
.home {
  display: grid;
  gap: var(--space-4);
}
.home__note {
  color: var(--color-text-2);
}
.home__grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(240px, 1fr));
  gap: var(--space-4);
}
.home__link {
  color: inherit;
  text-decoration: none;
}
</style>
