<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ABanner, AButton, ALogo } from '@/shared/ui'
import LocaleSwitch from '@/shared/i18n/LocaleSwitch.vue'
import { afterAuthTarget } from '@/shared/lib/returnTo'
import { useAuthStore } from '../store'

/** Codes the backend puts in `/login?error=` after a failed Twitch round trip. */
const loginErrors = [
  'login_failed',
  'login_cancelled',
  'login_expired',
  'login_unavailable',
  'blocked',
] as const
type LoginError = (typeof loginErrors)[number]

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const { t, locale } = useI18n()

const app = computed(() => t('app.name'))
const returnTo = computed(() => afterAuthTarget(route.query.returnTo))
/**
 * Viewers come from the privacy form and moderators from an invite: neither has an account "you
 * stream from".
 */
const lead = computed(() => {
  const [, from] = /^\/(privacy|invite)\/?(?:[?#]|$)/.exec(returnTo.value) ?? []
  if (from === 'invite') return t('login.leadInvite')
  return from ? t('login.leadViewer') : t('login.lead')
})

const errorMessage = computed(() => {
  const raw = route.query.error
  const code = Array.isArray(raw) ? raw[0] : raw
  if (typeof code !== 'string' || code === '') return undefined
  const known: LoginError = (loginErrors as readonly string[]).includes(code)
    ? (code as LoginError)
    : 'login_failed'
  return t(`login.errors.${known}`)
})

// Decorative sample board from the design; names are titles, not UI copy.
const sampleLots = [
  { number: 7, name: 'Elden Ring', total: 9000 },
  { number: 15, name: 'Hades II', total: 6420 },
  { number: 3, name: 'Frieren', total: 5200 },
]
const formatPoints = (value: number) => new Intl.NumberFormat(locale.value).format(value)

const redirecting = ref(false)
function logIn() {
  redirecting.value = true
  auth.login(returnTo.value)
}

// Back from Twitch restores this page from the back/forward cache with the button still
// spinning; pageshow fires then, so the user can log in again.
function onPageShow() {
  redirecting.value = false
}
onMounted(() => window.addEventListener('pageshow', onPageShow))
onBeforeUnmount(() => window.removeEventListener('pageshow', onPageShow))

const retrying = ref(false)
async function retry() {
  retrying.value = true
  try {
    await auth.fetchMe()
    if (auth.isAuthenticated) await router.replace(returnTo.value)
  } catch {
    /* still unreachable: the banner stays */
  } finally {
    retrying.value = false
  }
}
</script>

<template>
  <div class="login">
    <section class="login__hero" :aria-label="t('login.aboutLabel', { app })">
      <ALogo :label="app" size="lg" tone="inherit" />
      <div class="login__pitch">
        <p class="login__tagline">{{ t('login.tagline') }}</p>
        <p class="login__lead">{{ t('login.pitch') }}</p>
      </div>
      <div class="login__lots" aria-hidden="true">
        <div
          v-for="(lot, index) in sampleLots"
          :key="lot.number"
          class="login__lot"
          :class="{ 'login__lot--leader': index === 0 }"
        >
          <span class="a-lot-number">#{{ lot.number }}</span>
          <span class="login__lot-name">{{ lot.name }}</span>
          <span class="login__lot-total a-num">{{ formatPoints(lot.total) }}</span>
        </div>
      </div>
    </section>

    <main class="login__panel">
      <div class="login__form">
        <LocaleSwitch class="login__locale" />
        <h1 class="login__title">{{ t('login.title', { app }) }}</h1>
        <p class="login__subtitle" data-test="login-lead">{{ lead }}</p>

        <ABanner
          v-if="errorMessage"
          tone="danger"
          icon="alert-triangle"
          compact
          data-test="login-error"
        >
          {{ errorMessage }}
        </ABanner>
        <ABanner v-else-if="auth.loadError" tone="warning" compact data-test="login-unreachable">
          {{ t('login.unreachable', { app }) }}
          <template #actions>
            <AButton size="sm" variant="secondary" :loading="retrying" @click="retry">
              {{ t('common.retry') }}
            </AButton>
          </template>
        </ABanner>

        <AButton
          size="lg"
          block
          icon-start="tv"
          :loading="redirecting"
          data-test="login-button"
          @click="logIn"
        >
          {{ t('login.button') }}
        </AButton>
        <p class="login__privacy">{{ t('login.privacy', { app }) }}</p>
      </div>
    </main>
  </div>
</template>

<style scoped>
.login {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-5);
  min-height: 100dvh;
  padding: var(--space-5);
  background: var(--color-bg);
}

.login__hero {
  display: flex;
  flex: 1 1 520px;
  flex-direction: column;
  justify-content: space-between;
  gap: var(--space-8);
  min-width: 0;
  padding: var(--space-12);
  border-radius: var(--radius-xl);
  background: var(--color-accent);
  color: var(--color-on-accent);
}

.login__pitch {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}

.login__tagline {
  font-family: var(--font-display);
  font-size: var(--font-size-hero);
  font-weight: var(--font-weight-medium);
  line-height: var(--line-height-hero);
  letter-spacing: var(--letter-spacing-hero);
  overflow-wrap: break-word;
  max-width: 10ch;
}

.login__lead {
  max-width: 440px;
  font-size: var(--font-size-2xl);
}

.login__lots {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  max-width: 440px;
}

.login__lot {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-height: var(--control-height-md);
  padding: 0 var(--space-4);
  border: var(--border-width-strong) solid var(--color-on-accent);
  border-radius: var(--radius-md);
  font-weight: var(--font-weight-medium);
}

.login__lot--leader {
  background: var(--color-on-accent);
  color: var(--color-accent);
}

.login__lot-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.login__lot-total {
  font-family: var(--font-display);
  font-weight: var(--font-weight-semibold);
}

.login__panel {
  display: flex;
  flex: 1 1 480px;
  align-items: center;
  justify-content: center;
  min-width: 0;
  padding: var(--space-8);
}

.login__form {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  width: 100%;
  max-width: 420px;
}

.login__locale {
  align-self: flex-end;
}

.login__title {
  font-family: var(--font-display);
  font-size: var(--font-size-8xl);
  font-weight: var(--font-weight-medium);
  line-height: var(--line-height-tight);
  letter-spacing: var(--letter-spacing-display);
}

.login__subtitle {
  color: var(--color-text-2);
  font-size: var(--font-size-xl);
}

.login__privacy {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

@media (max-width: 640px) {
  .login {
    flex-direction: column;
    flex-wrap: nowrap;
    gap: var(--space-3);
    padding: var(--space-3);
  }

  .login__hero {
    flex: none;
    gap: var(--space-6);
    padding: var(--space-6);
  }

  .login__lead {
    font-size: var(--font-size-xl);
  }

  .login__lots {
    display: none;
  }

  .login__panel {
    flex: none;
    padding: var(--space-4) var(--space-2);
  }

  .login__title {
    font-size: var(--font-size-6xl);
  }
}
</style>
