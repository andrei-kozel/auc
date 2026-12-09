<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'
import { AButton, ALogo, useToast } from '@/shared/ui'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useAuthStore } from '@/features/auth/store'

/**
 * Page frame of the moderator pages (M4-08): a slim header instead of the streamer's navigation
 * rail, which links to streamer-only pages and does not fit a 360 px phone. Moderators need not
 * have a handle, so the own board is linked only for streamers. `wide` lets the desktop board
 * use the full width.
 */
withDefaults(defineProps<{ wide?: boolean }>(), { wide: false })

const { t } = useI18n()
const auth = useAuthStore()
const router = useRouter()
const toast = useToast()
const loggingOut = ref(false)

async function logout() {
  if (loggingOut.value) return
  loggingOut.value = true
  try {
    await auth.logout()
    await router.push('/login')
  } catch (error) {
    toast.show({ message: apiErrorMessage(error, t), tone: 'danger' })
  } finally {
    loggingOut.value = false
  }
}
</script>

<template>
  <div class="mod-frame">
    <header class="mod-frame__bar">
      <RouterLink to="/mod" class="mod-frame__home" :aria-label="t('moderating.title')">
        <ALogo :label="t('app.name')" tone="accent" mark-only />
        <span class="mod-frame__brand">{{ t('moderating.title') }}</span>
      </RouterLink>
      <nav class="mod-frame__nav" :aria-label="t('moderating.navLabel')">
        <RouterLink v-if="auth.hasHandle" to="/" class="mod-frame__link" data-test="mod-own-board">
          {{ t('moderating.ownBoard') }}
        </RouterLink>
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
    <main class="mod-frame__main" :class="{ 'mod-frame__main--wide': wide }">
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
  padding: var(--space-3);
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

.mod-frame__link {
  display: inline-flex;
  align-items: center;
  min-height: var(--control-height-md);
  padding: 0 var(--space-3);
  border-radius: var(--radius-control);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}

.mod-frame__main {
  width: 100%;
  max-width: 720px;
  min-width: 0;
  margin: 0 auto;
}

.mod-frame__main--wide {
  max-width: none;
}

@media (min-width: 768px) {
  .mod-frame {
    padding: var(--space-5);
  }
}
</style>
