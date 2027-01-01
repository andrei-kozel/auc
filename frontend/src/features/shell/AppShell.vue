<script setup lang="ts">
import { computed, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import { AIcon, ALogo, type IconName } from '@/shared/ui'
import { useIntegrationsStore } from '@/features/integrations/store'
import ReauthBanner from '@/features/integrations/components/ReauthBanner.vue'
import { useModerationStore } from '@/features/moderation/store'
import ProfileMenu from './ProfileMenu.vue'

/**
 * Page frame for signed-in pages: the navigation rail from the board design and a main area.
 * Every page starts beside the rail; `wide` lets the board and the wheel use the full desktop
 * width, the others end at `--layout-max-width` (DT-12). `screen` makes the main area one window
 * high where there is room for it: what is in it scrolls inside, the page does not (DT-01).
 */
withDefaults(defineProps<{ wide?: boolean; screen?: boolean }>(), { wide: false, screen: false })

const { t } = useI18n()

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
      <ul class="shell__group" :style="{ flexGrow: top.length }">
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
              <AIcon :name="item.icon" :size="24" />
            </a>
          </RouterLink>
        </li>
      </ul>
      <div class="shell__spacer" />
      <div class="shell__profile"><ProfileMenu /></div>
    </nav>
    <main class="shell__main" :class="{ 'shell__main--wide': wide, 'shell__main--screen': screen }">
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

.shell__main {
  flex: 1 1 auto;
  min-width: 0;
  max-width: var(--layout-max-width);
}

.shell__notices:not(:empty) {
  margin-bottom: var(--space-4);
}

.shell__main--wide {
  max-width: none;
}

@media (min-width: 900px) and (min-height: 600px) {
  .shell__main--screen {
    display: flex;
    flex-direction: column;
    height: calc(100dvh - 2 * var(--space-5));
  }
}

/* Where the page begins beside the rail: messages (AToastRegion) and the log stand there. */
:global(html:has(.shell)) {
  --layout-left: calc(72px + 2 * var(--space-5));
}

/* A phone on its side: the rail is as high as the window, so every page keeps its height for its
   content. The logo leads to the board, like the first link. */
@media (max-height: 500px) and (min-width: 641px) {
  .shell {
    gap: var(--space-3);
    padding: var(--space-3);
  }

  .shell__rail {
    top: var(--space-3);
    flex-basis: 60px;
    gap: 0;
    min-height: calc(100dvh - 2 * var(--space-3));
    padding: var(--space-1) 0;
  }

  .shell__logo {
    display: none;
  }

  .shell__group {
    gap: 0;
  }
}

/* Phones: the rail is a bar fixed to the bottom of the screen. Six destinations and the profile
   menu fit 360 px at full touch size without the logo, which leads to the board like the first of
   them. */
@media (max-width: 640px) {
  .shell {
    /* The bar's lower padding and the phone's own strip (the iPhone's home line) share their room. */
    --shell-bar-end: max(var(--space-2), env(safe-area-inset-bottom, 0px));
    /* Height the bar takes from the screen; what sticks to the bottom of a page adds it. */
    --shell-bar-height: calc(var(--touch-target-min) + var(--space-2) + var(--shell-bar-end));
    flex-direction: column;
    padding: var(--space-3);
    padding-bottom: calc(var(--shell-bar-height) + var(--space-4));
  }

  .shell__rail {
    position: fixed;
    inset: auto 0 0;
    z-index: var(--z-nav);
    flex-direction: row;
    gap: 0;
    height: var(--shell-bar-height);
    min-height: 0;
    padding: var(--space-2) var(--space-2) var(--shell-bar-end);
    border-top: var(--border-width) solid var(--color-border);
    border-radius: 0;
    box-shadow: var(--shadow-2);
  }

  .shell__logo,
  .shell__spacer {
    display: none;
  }

  /* Every item gets the same share of the width, the profile menu included. */
  .shell__group {
    flex: 1 1 0;
    flex-direction: row;
    justify-content: space-around;
    gap: 0;
  }

  .shell__profile {
    flex: 1 1 0;
    display: flex;
    justify-content: center;
  }

  /* In the column layout main must not grow to its content (a wide table), or the page scrolls
     sideways (QA-6). Wide content scrolls inside its own container instead. */
  .shell__main {
    width: 100%;
  }

  /* Tabbing to a control under the bar scrolls it into the open. */
  :global(html:has(.shell)) {
    scroll-padding-bottom: calc(var(--touch-target-min) + var(--space-8));
  }
}
</style>
