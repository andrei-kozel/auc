<script setup lang="ts">
import { computed, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import { AAvatar, AIcon, ALogo, type IconName } from '@/shared/ui'
import { useAuthStore } from '@/features/auth/store'
import { useIntegrationsStore } from '@/features/integrations/store'
import ReauthBanner from '@/features/integrations/components/ReauthBanner.vue'
import { useModerationStore } from '@/features/moderation/store'

/**
 * Page frame for signed-in pages: the navigation rail from the board design and a main area.
 * `wide` lets the board use the full desktop width.
 */
withDefaults(defineProps<{ wide?: boolean }>(), { wide: false })

const { t } = useI18n()
const auth = useAuthStore()
const name = computed(() => auth.me?.user.displayName ?? '')

// Every page change (a new view mounts its own shell; one view can also change its path)
// refetches the Twitch status quietly, so a revoked token shows the Reconnect banner on pages
// that do not hold the socket (M3 review M27, owner decision: option c). Also refreshes the
// moderating list so grants gained or lost show/hide the /mod link. Both are throttled in their
// stores.
const route = useRoute()
const integrations = useIntegrationsStore()
const moderation = useModerationStore()
const onModRoute = computed(() => {
  const path = route?.path ?? ''
  return path === '/mod' || path.startsWith('/mod/')
})

onMounted(() => {
  // /mod views load the list fresh on mount themselves.
  if (!onModRoute.value) void moderation.ensureLoaded().catch(() => {})
})

watch(
  () => route?.path,
  () => {
    integrations.refreshOnNavigation()
    if (!onModRoute.value) moderation.refreshOnNavigation()
  },
  { immediate: true },
)

const top = computed<{ to: string; icon: IconName; key: string; exact?: boolean }[]>(() => {
  const items: { to: string; icon: IconName; key: string; exact?: boolean }[] = [
    { to: '/', icon: 'gavel', key: 'nav.board', exact: true },
    { to: '/wheel', icon: 'target', key: 'nav.wheel' },
    { to: '/history', icon: 'clock', key: 'nav.history' },
    { to: '/dashboard', icon: 'chart', key: 'nav.dashboard' },
    { to: '/redemptions', icon: 'coins', key: 'nav.redemptions' },
  ]
  if (moderation.moderatesAnyone || onModRoute.value) {
    items.push({ to: '/mod', icon: 'shield', key: 'nav.moderating' })
  }
  return items
})

function isItemActive(
  item: { to: string; exact?: boolean },
  isActive: boolean,
  isExactActive: boolean,
): boolean {
  if (item.exact) return isExactActive
  const path = route?.path ?? ''
  return isActive || path === item.to || path.startsWith(`${item.to}/`)
}
</script>

<template>
  <div class="shell">
    <nav class="shell__rail" :aria-label="t('nav.label')">
      <RouterLink to="/" class="shell__logo" :aria-label="t('nav.home', { app: t('app.name') })">
        <ALogo :label="t('app.name')" tone="accent" mark-only />
      </RouterLink>
      <ul class="shell__group">
        <li v-for="item in top" :key="item.to">
          <RouterLink v-slot="{ href, navigate, isActive, isExactActive }" :to="item.to" custom>
            <a
              :href="href"
              class="shell__link"
              :class="{ 'shell__link--active': isItemActive(item, isActive, isExactActive) }"
              :aria-current="isItemActive(item, isActive, isExactActive) ? 'page' : undefined"
              :aria-label="t(item.key)"
              :title="t(item.key)"
              @click="navigate"
            >
              <AIcon :name="item.icon" :size="20" />
            </a>
          </RouterLink>
        </li>
      </ul>
      <div class="shell__spacer" />
      <ul class="shell__group">
        <li>
          <RouterLink v-slot="{ href, navigate, isActive }" to="/settings" custom>
            <a
              :href="href"
              class="shell__link"
              :class="{ 'shell__link--active': isActive }"
              :aria-current="isActive ? 'page' : undefined"
              :aria-label="t('nav.settings')"
              :title="t('nav.settings')"
              @click="navigate"
            >
              <AIcon name="sliders" :size="20" />
            </a>
          </RouterLink>
        </li>
        <li>
          <RouterLink v-slot="{ href, navigate, isActive }" to="/account" custom>
            <a
              :href="href"
              class="shell__avatar"
              :class="{ 'shell__avatar--active': isActive }"
              :aria-current="isActive ? 'page' : undefined"
              :aria-label="t('nav.account', { name })"
              :title="name"
              @click="navigate"
            >
              <AAvatar :name="name || '?'" size="sm" tone="soft" decorative />
            </a>
          </RouterLink>
        </li>
      </ul>
    </nav>
    <main class="shell__main" :class="{ 'shell__main--wide': wide }">
      <div class="shell__notices">
        <ReauthBanner />
      </div>
      <slot />
    </main>
  </div>
</template>

<style scoped>
.shell {
  display: flex;
  gap: var(--space-5);
  min-height: 100dvh;
  padding: var(--space-5);
  background: var(--color-bg);
}

.shell__rail {
  position: sticky;
  top: var(--space-5);
  flex: 0 0 72px;
  align-self: flex-start;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-5);
  min-height: calc(100dvh - 2 * var(--space-5));
  padding: var(--space-4) 0;
  border-radius: var(--radius-xl);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.shell__logo {
  display: flex;
  color: var(--color-accent-fg);
  border-radius: var(--radius-pill);
}

.shell__group {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  list-style: none;
}

.shell__spacer {
  flex: 1 1 auto;
}

.shell__link {
  display: flex;
  align-items: center;
  justify-content: center;
  width: var(--control-height-md);
  height: var(--control-height-md);
  border-radius: var(--radius-control);
  color: var(--color-text-2);
  text-decoration: none;
  transition:
    background-color var(--duration-fast) var(--ease-standard),
    color var(--duration-fast) var(--ease-standard);
}

.shell__link:hover {
  background: var(--color-surface-2);
  color: var(--color-text);
}

.shell__link--active,
.shell__link--active:hover {
  background: var(--color-accent);
  color: var(--color-on-accent);
}

.shell__avatar {
  display: flex;
  border-radius: var(--radius-pill);
  outline-offset: 2px;
}

.shell__avatar--active {
  box-shadow: 0 0 0 2px var(--color-accent);
}

.shell__main {
  flex: 1 1 auto;
  min-width: 0;
  max-width: var(--layout-max-width);
  margin: 0 auto;
}

.shell__notices:not(:empty) {
  margin-bottom: var(--space-4);
}

.shell__main--wide {
  max-width: none;
}

@media (max-width: 640px) {
  .shell {
    flex-direction: column;
    padding: var(--space-3);
  }

  .shell__rail {
    position: static;
    flex-direction: row;
    min-height: 0;
    padding: var(--space-2) var(--space-3);
    align-self: stretch;
  }

  .shell__group {
    flex-direction: row;
  }

  /* In the column layout auto margins would stop main from stretching, so it grew to its
     content (a wide table) and the page scrolled sideways (QA-6). Wide content scrolls inside
     its own container instead. */
  .shell__main {
    width: 100%;
    margin: 0;
  }
}

/* The rail as a top bar: up to seven destinations must fit 360 px (QA-6), the avatar included:
   with the next larger gap it stuck out of the bar (M5-12). */
@media (max-width: 480px) {
  .shell__rail {
    gap: var(--space-1);
    padding: var(--space-1-5) var(--space-2);
  }

  .shell__group {
    gap: var(--space-1);
  }

  .shell__link {
    width: var(--control-height-sm);
    height: var(--control-height-sm);
  }
}
</style>
