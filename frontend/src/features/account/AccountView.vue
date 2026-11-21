<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { AAvatar, AButton, ACard, useToast } from '@/shared/ui'
import AppShell from '@/features/shell/AppShell.vue'
import LocaleSwitch from '@/shared/i18n/LocaleSwitch.vue'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useAuthStore } from '@/features/auth/store'

const auth = useAuthStore()
const router = useRouter()
const toast = useToast()
const { t } = useI18n()

const name = computed(() => auth.me?.user.displayName ?? '')
const handle = computed(() => auth.me?.streamer?.handle ?? '')
const publicUrl = computed(() => `${window.location.host}/@${handle.value}`)

const busy = ref<'one' | 'all' | null>(null)

async function logOut(scope: 'one' | 'all') {
  busy.value = scope
  try {
    await (scope === 'all' ? auth.logoutAll() : auth.logout())
    await router.replace('/login')
  } catch (error) {
    toast.show({
      message: `${t('account.logoutFailed')} ${apiErrorMessage(error, t)}`,
      tone: 'danger',
    })
  } finally {
    busy.value = null
  }
}
</script>

<template>
  <AppShell>
    <main class="home__main">
      <header class="home__header">
        <LocaleSwitch />
      </header>

      <ACard
        as="section"
        padding="lg"
        radius="xl"
        class="home__profile"
        aria-labelledby="home-title"
      >
        <div class="home__who">
          <AAvatar :name="name" size="lg" tone="accent" decorative />
          <div class="home__names">
            <h1 id="home-title" class="home__title" data-test="home-greeting">
              {{ t('account.greeting', { name }) }}
            </h1>
            <p class="home__handle a-num" data-test="home-handle">@{{ handle }}</p>
          </div>
        </div>
        <dl class="home__facts">
          <div>
            <dt class="a-text-label">{{ t('account.publicPageLabel') }}</dt>
            <dd class="home__url">{{ publicUrl }}</dd>
          </div>
        </dl>
      </ACard>

      <ACard as="section" padding="lg" radius="xl" aria-labelledby="home-sessions">
        <h2 id="home-sessions" class="a-text-h2">{{ t('account.sessionsTitle') }}</h2>
        <div class="home__actions">
          <AButton
            variant="secondary"
            icon-start="log-out"
            :loading="busy === 'one'"
            :disabled="busy === 'all'"
            data-test="logout"
            @click="logOut('one')"
          >
            {{ t('common.logout') }}
          </AButton>
          <AButton
            variant="danger"
            :loading="busy === 'all'"
            :disabled="busy === 'one'"
            data-test="logout-all"
            @click="logOut('all')"
          >
            {{ t('common.logoutAll') }}
          </AButton>
        </div>
        <p class="a-text-small">{{ t('account.logoutAllHint') }}</p>
      </ACard>
    </main>
  </AppShell>
</template>

<style scoped>
.home__main {
  width: 100%;
  max-width: 720px;
  margin: 0 auto;
}

.home__header {
  display: flex;
  justify-content: flex-end;
}

.home__main {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.home__who {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  min-width: 0;
}

.home__names {
  min-width: 0;
}

.home__title {
  font-family: var(--font-display);
  font-size: var(--font-size-6xl);
  font-weight: var(--font-weight-bold);
  line-height: var(--line-height-heading);
  overflow-wrap: anywhere;
}

.home__handle {
  color: var(--color-accent-fg);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-semibold);
  overflow-wrap: anywhere;
}

.home__facts {
  margin: 0;
}

.home__url {
  margin: var(--space-1) 0 0;
  overflow-wrap: anywhere;
}

.home__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2-5);
}

@media (max-width: 640px) {
  .home__title {
    font-size: var(--font-size-4xl);
  }

  .home__actions > * {
    flex: 1 1 100%;
  }
}
</style>
