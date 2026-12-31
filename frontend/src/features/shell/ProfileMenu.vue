<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import { AAvatar, AIcon, APopover, type IconName } from '@/shared/ui'
import { useAuthStore } from '@/features/auth/store'

/** The avatar at the end of the navigation bar: who is signed in, Settings and Account. */
const { t } = useI18n()
const auth = useAuthStore()
const route = useRoute()

const open = ref(false)
const name = computed(() => auth.me?.user.displayName ?? '')
const handle = computed(() => auth.me?.streamer?.handle ?? '')

const items = computed<{ to: string; icon: IconName; label: string; current: boolean }[]>(() =>
  [
    { to: '/settings', icon: 'sliders' as const, label: t('nav.settings') },
    { to: '/account', icon: 'user' as const, label: t('nav.accountPage') },
  ].map((item) => ({ ...item, current: route?.path === item.to })),
)
const active = computed(() => items.value.some((item) => item.current))
</script>

<template>
  <!-- Prefers the side above (the desktop rail ends at the bottom); in the phone's top bar the
       popover flips below by itself. -->
  <APopover
    v-model:open="open"
    :label="t('nav.account', { name })"
    placement="top-start"
    :width="240"
  >
    <template #trigger="{ toggle, triggerProps }">
      <button
        type="button"
        class="profile-menu__trigger"
        :class="{ 'profile-menu__trigger--active': active }"
        v-bind="triggerProps"
        :aria-label="t('nav.account', { name })"
        :title="name"
        data-test="profile-menu"
        @click="toggle"
      >
        <AAvatar :name="name || '?'" tone="soft" decorative />
      </button>
    </template>
    <template #default="{ close }">
      <div class="profile-menu__who">
        <p class="profile-menu__name">{{ name }}</p>
        <p v-if="handle" class="profile-menu__handle">@{{ handle }}</p>
      </div>
      <ul class="profile-menu__list">
        <li v-for="item in items" :key="item.to">
          <RouterLink
            :to="item.to"
            class="profile-menu__link"
            :class="{ 'profile-menu__link--current': item.current }"
            :aria-current="item.current ? 'page' : undefined"
            @click="close(false)"
          >
            <AIcon :name="item.icon" :size="20" />
            {{ item.label }}
          </RouterLink>
        </li>
      </ul>
    </template>
  </APopover>
</template>

<style scoped>
.profile-menu__trigger {
  display: flex;
  align-items: center;
  justify-content: center;
  width: var(--touch-target-min);
  height: var(--touch-target-min);
  padding: 0;
  border: 0;
  border-radius: var(--radius-pill);
  background: transparent;
  color: inherit;
  cursor: pointer;
}

.profile-menu__trigger:hover,
.profile-menu__trigger[aria-expanded='true'] {
  background: var(--color-surface-2);
}

.profile-menu__trigger--active {
  box-shadow: inset 0 0 0 2px var(--color-accent);
}

.profile-menu__who {
  padding: var(--space-1) var(--space-2) var(--space-3);
  border-bottom: var(--border-width) solid var(--color-border);
  overflow-wrap: anywhere;
}

.profile-menu__name {
  font-weight: var(--font-weight-medium);
}

.profile-menu__handle {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.profile-menu__list {
  margin: var(--space-2) 0 0;
  padding: 0;
  list-style: none;
}

.profile-menu__link {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-height: var(--touch-target-min);
  padding: 0 var(--space-2);
  border-radius: var(--radius-sm);
  color: var(--color-text);
  text-decoration: none;
}

.profile-menu__link:hover {
  background: var(--color-surface-2);
}

.profile-menu__link--current {
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}
</style>
