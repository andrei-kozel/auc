<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ABanner, AButton, AIcon, AInput, ALogo } from '@/shared/ui'
import LocaleSwitch from '@/shared/i18n/LocaleSwitch.vue'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { isApiError, isUnauthorized } from '@/shared/api/http'
import {
  CodeHandleInvalid,
  CodeHandleReserved,
  CodeHandleTaken,
  CodeHasHandle,
} from '@/shared/api/generated/dto'
import { afterAuthTarget } from '@/shared/lib/returnTo'
import { useAuthStore } from '../store'
import { localHandleProblem } from '../handle'
import { useHandleAvailability, type HandleReason } from '../useHandleAvailability'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const { t } = useI18n()

const app = computed(() => t('app.name'))
const returnTo = computed(() => afterAuthTarget(route.query.returnTo))
const host = window.location.host

const handle = ref((auth.me?.suggestedHandle ?? '').toLowerCase())
/** Lower-cases as the user types; everything else is reported, not silently changed. */
const handleInput = computed({
  get: () => handle.value,
  set: (value: string | number) => {
    handle.value = String(value).toLowerCase()
  },
})

/**
 * Lower-cases the field itself. v-model alone misses one case: when the lower-cased text
 * equals the current handle ('foo' → 'Foo'), nothing reactive changes, so the input would keep
 * showing 'Foo'. Runs on the native input (AInput passes listeners through).
 */
function lowerCaseField(event: Event) {
  const el = event.target
  if (!(el instanceof HTMLInputElement) || (event as InputEvent).isComposing) return
  const lower = el.value.toLowerCase()
  if (lower === el.value) return
  const { selectionStart, selectionEnd } = el
  el.value = lower
  if (selectionStart !== null && selectionEnd !== null) {
    el.setSelectionRange(
      Math.min(selectionStart, lower.length),
      Math.min(selectionEnd, lower.length),
    )
  }
}

const { result, markUnavailable } = useHandleAvailability(handle)
const inputRef = ref<InstanceType<typeof AInput>>()

const reasonKeys: Record<string, string> = {
  [CodeHandleInvalid]: 'onboarding.reasons.handle_invalid',
  [CodeHandleReserved]: 'onboarding.reasons.handle_reserved',
  [CodeHandleTaken]: 'onboarding.reasons.handle_taken',
  tooShort: 'onboarding.reasons.tooShort',
  tooLong: 'onboarding.reasons.tooLong',
  invalidChars: 'onboarding.reasons.invalidChars',
}
const reasonMessage = (reason: HandleReason) =>
  t(reasonKeys[reason] ?? 'onboarding.reasons.handle_invalid')

const unavailableMessage = computed(() =>
  result.value.state === 'unavailable' ? reasonMessage(result.value.reason) : undefined,
)

const status = computed(() => {
  switch (result.value.state) {
    case 'pending':
      return { tone: 'muted', text: t('onboarding.checking') }
    case 'available':
      return { tone: 'success', text: t('onboarding.available') }
    case 'error':
      return { tone: 'warning', text: t('onboarding.checkFailed') }
    default:
      return undefined
  }
})

const submitting = ref(false)
const submitError = ref<string>()
const canSubmit = computed(
  () =>
    handle.value !== '' &&
    localHandleProblem(handle.value) === null &&
    result.value.state !== 'unavailable',
)

async function submit() {
  if (!canSubmit.value || submitting.value) return
  submitError.value = undefined
  submitting.value = true
  const value = handle.value
  try {
    await auth.claimHandle(value)
    await router.replace(returnTo.value)
  } catch (error) {
    if (!isApiError(error)) {
      submitError.value = t('errors.unknown')
    } else if (
      error.code === CodeHandleTaken ||
      error.code === CodeHandleInvalid ||
      error.code === CodeHandleReserved
    ) {
      // Only about the handle we sent: the user may have typed another one meanwhile.
      if (handle.value === value) {
        markUnavailable(value, error.code)
        inputRef.value?.focus()
      }
    } else if (error.code === CodeHasHandle) {
      // Picked in another tab meanwhile: reload the account, then nothing left to do here.
      try {
        const current = await auth.fetchMe()
        if (current === null) await toLogin()
        else await router.replace(returnTo.value)
      } catch (refreshError) {
        submitError.value = apiErrorMessage(refreshError, t)
      }
    } else if (isUnauthorized(error)) {
      await toLogin()
    } else {
      submitError.value = apiErrorMessage(error, t)
    }
  } finally {
    submitting.value = false
  }
}

function toLogin() {
  return router.replace({ path: '/login', query: { returnTo: route.fullPath } })
}

const loggingOut = ref(false)
async function logOut() {
  loggingOut.value = true
  try {
    await auth.logout()
    await router.replace('/login')
  } catch (error) {
    submitError.value = apiErrorMessage(error, t)
  } finally {
    loggingOut.value = false
  }
}
</script>

<template>
  <div class="onboarding">
    <header class="onboarding__header">
      <ALogo :label="app" />
      <LocaleSwitch />
    </header>

    <main class="onboarding__main">
      <section class="onboarding__card" aria-labelledby="onboarding-title">
        <p class="onboarding__eyebrow">{{ t('onboarding.eyebrow') }}</p>
        <h1 id="onboarding-title" class="onboarding__title">{{ t('onboarding.title') }}</h1>
        <p class="onboarding__lead">{{ t('onboarding.lead', { app }) }}</p>

        <form class="onboarding__form" novalidate @submit.prevent="submit">
          <AInput
            ref="inputRef"
            v-model="handleInput"
            :label="t('onboarding.label')"
            :hint="t('onboarding.hint')"
            :error="unavailableMessage"
            autocomplete="off"
            autocapitalize="none"
            spellcheck="false"
            :readonly="submitting"
            data-test="handle-input"
            @input="lowerCaseField"
          >
            <template #start><span class="onboarding__at" aria-hidden="true">@</span></template>
          </AInput>

          <p role="status" class="onboarding__status" data-test="handle-status">
            <template v-if="status">
              <AIcon
                v-if="status.tone === 'success'"
                name="check"
                :size="16"
                class="onboarding__status-icon"
              />
              <span :class="`onboarding__status--${status.tone}`">{{ status.text }}</span>
            </template>
            <span v-else-if="unavailableMessage" class="a-visually-hidden">
              {{ unavailableMessage }}
            </span>
          </p>

          <div class="onboarding__preview">
            <span class="a-text-label">{{ t('onboarding.previewLabel') }}</span>
            <span class="onboarding__url" data-test="handle-preview"
              >{{ host }}/@<strong>{{ handle }}</strong></span
            >
          </div>

          <ABanner
            v-if="submitError"
            tone="danger"
            icon="alert-triangle"
            compact
            data-test="submit-error"
          >
            {{ submitError }}
          </ABanner>

          <div class="onboarding__actions">
            <AButton
              type="submit"
              size="lg"
              icon-end="arrow-right"
              :disabled="!canSubmit"
              :loading="submitting"
              data-test="handle-submit"
            >
              {{ t('onboarding.submit') }}
            </AButton>
          </div>
        </form>

        <p class="onboarding__account">
          <span v-if="auth.me">{{
            t('onboarding.signedInAs', { name: auth.me.user.displayName })
          }}</span>
          <AButton variant="ghost" size="sm" :loading="loggingOut" @click="logOut">
            {{ t('onboarding.notYou') }}
          </AButton>
        </p>
      </section>
    </main>
  </div>
</template>

<style scoped>
.onboarding {
  display: flex;
  flex-direction: column;
  gap: var(--space-6);
  min-height: 100dvh;
  padding: var(--space-8) var(--space-12);
  background: var(--color-bg);
}

.onboarding__header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}

.onboarding__main {
  display: flex;
  flex: 1;
  justify-content: center;
  align-items: flex-start;
}

.onboarding__card {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  width: 100%;
  max-width: 640px;
  padding: var(--space-8);
  border-radius: var(--radius-xl);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.onboarding__eyebrow {
  color: var(--color-accent-fg);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
}

.onboarding__title {
  font-family: var(--font-display);
  font-size: var(--font-size-8xl);
  font-weight: var(--font-weight-medium);
  line-height: var(--line-height-tight);
  letter-spacing: var(--letter-spacing-display);
}

.onboarding__lead {
  color: var(--color-text-2);
  font-size: var(--font-size-xl);
}

.onboarding__form {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.onboarding__at {
  color: var(--color-text-2);
  font-weight: var(--font-weight-medium);
}

.onboarding__status {
  display: flex;
  align-items: center;
  gap: var(--space-1-5);
  min-height: var(--space-5);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
}

.onboarding__status-icon,
.onboarding__status--success {
  color: var(--color-success);
}

.onboarding__status--muted {
  color: var(--color-text-2);
}

.onboarding__status--warning {
  color: var(--color-warning);
}

.onboarding__preview {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-control);
  background: var(--color-surface-2);
}

.onboarding__url {
  overflow-wrap: anywhere;
  color: var(--color-text-2);
  font-size: var(--font-size-lg);
}

.onboarding__url strong {
  color: var(--color-text);
  font-weight: var(--font-weight-medium);
}

.onboarding__actions {
  display: flex;
  justify-content: flex-end;
  margin-top: var(--space-2);
}

.onboarding__account {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  padding-top: var(--space-4);
  border-top: var(--border-width) solid var(--color-border);
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

@media (max-width: 640px) {
  .onboarding {
    gap: var(--space-4);
    padding: var(--space-4) var(--space-3);
  }

  .onboarding__card {
    padding: var(--space-5);
    border-radius: var(--radius-lg);
  }

  .onboarding__title {
    font-size: var(--font-size-6xl);
  }

  .onboarding__actions > * {
    width: 100%;
  }
}
</style>
