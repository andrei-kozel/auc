<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { AButton, ALogo } from '@/shared/ui'
import { useAuthStore } from '@/features/auth/store'
import AppShell from '@/features/shell/AppShell.vue'
import { useLogout } from '../useLogout'

/**
 * Page frame of the moderator pages (M4-08): streamers (users with a handle) keep the main
 * navigation rail (`AppShell`) so `/mod` and `/mod/:handle` stay part of the app's navigation;
 * moderators without a handle get a slim header with no streamer-only links. `wide` lets the
 * desktop board use the full width. `bare` leaves the slim header out: the board has its own
 * (BoardTopBar, PhoneHeader), with the way back and Log out in it. `screen`: see AppShell.
 */
withDefaults(defineProps<{ wide?: boolean; bare?: boolean; screen?: boolean }>(), {
  wide: false,
  bare: false,
  screen: false,
})

const { t } = useI18n()
const auth = useAuthStore()
const { loggingOut, logout } = useLogout()
</script>

<template>
  <AppShell v-if="auth.hasHandle" :wide="wide" :screen="screen">
    <div
      class="mod-frame__content"
      :class="{ 'mod-frame__content--wide': wide, 'mod-frame__content--screen': screen }"
    >
      <slot />
    </div>
  </AppShell>
  <div v-else class="mod-frame">
    <header v-if="!bare" class="mod-frame__bar">
      <RouterLink to="/mod" class="mod-frame__home" :aria-label="t('moderating.title')">
        <ALogo :label="t('app.name')" tone="accent" mark-only />
        <span class="mod-frame__brand">{{ t('moderating.title') }}</span>
      </RouterLink>
      <nav class="mod-frame__nav" :aria-label="t('moderating.navLabel')">
        <AButton
          variant="ghost"
          icon-start="log-out"
          :loading="loggingOut"
          data-test="mod-logout"
          @click="logout"
        >
          {{ t('common.logout') }}
        </AButton>
      </nav>
    </header>
    <main
      class="mod-frame__main"
      :class="{ 'mod-frame__main--wide': wide, 'mod-frame__main--screen': screen }"
    >
      <slot />
    </main>
  </div>
</template>

<style scoped>
.mod-frame {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  min-height: 100dvh;
  padding: var(--space-3) var(--space-3) calc(var(--space-3) + env(safe-area-inset-bottom));
  background: var(--color-bg);
}

.mod-frame__bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
}

.mod-frame__home {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  min-height: var(--control-height-md);
  color: var(--color-accent-fg);
  border-radius: var(--radius-sm);
  text-decoration: none;
}

.mod-frame__brand {
  color: var(--color-text);
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
}

.mod-frame__nav {
  display: flex;
  align-items: center;
  gap: var(--space-1);
}

.mod-frame__content,
.mod-frame__main {
  width: 100%;
  max-width: 720px;
  min-width: 0;
}

/* Wide windows: from the same edge as every other page (DT-12). */
@media (max-width: 899px) {
  .mod-frame__content,
  .mod-frame__main {
    margin: 0 auto;
  }
}

.mod-frame__content--wide,
.mod-frame__main--wide {
  max-width: none;
}

/* One window high, as AppShell's main area. */
@media (min-width: 900px) and (min-height: 600px) {
  .mod-frame__content--screen,
  .mod-frame__main--screen {
    display: flex;
    flex: 1 1 0;
    flex-direction: column;
    min-height: 0;
  }

  .mod-frame:has(> .mod-frame__main--screen) {
    height: 100dvh;
  }
}

@media (min-width: 768px) {
  .mod-frame {
    padding: var(--space-5) var(--space-5) calc(var(--space-5) + env(safe-area-inset-bottom));
  }
}
</style>
