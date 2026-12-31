<script setup lang="ts">
import { computed, onMounted, ref, useId, useTemplateRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import { ABanner, AButton, ACheckbox, AInput, ASkeleton, ATextarea, useToast } from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import {
  CodeTurnstileFailed,
  PrivacyAccess,
  PrivacyErasure,
  type PrivacyRequestCreated,
} from '@/shared/api/generated/dto'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import PublicLayout from '@/features/public/components/PublicLayout.vue'
import { usePageMeta } from '@/features/public/usePageMeta'
import { publicConfig } from '@/features/report/config'
import TurnstileWidget from '@/features/report/components/TurnstileWidget.vue'
import { clearDraft, readDraft, saveDraft } from './draft'
import {
  MaxDetails,
  MaxHandles,
  MaxNicknameRunes,
  MaxNicknames,
  parseHandles,
  parseNicknames,
  privacyApi,
  statusLink,
} from './api'

/**
 * `/privacy` (M5-09, m5-design §8.1): ask for your data to be erased or sent to you. No email:
 * the requester keeps a status link, shown once. "Prove it with Twitch" stores the logged-in
 * Twitch account as proof (401 without a session).
 */
const { t } = useI18n()
const route = useRoute()
const toast = useToast()
const uid = useId()

const phase = ref<'loading' | 'configFailed' | 'off' | 'form' | 'sent'>('loading')
const siteKey = ref('')
const configError = ref<unknown>()

const kind = ref<string>(PrivacyErasure)
const handlesText = ref(typeof route.query.handle === 'string' ? route.query.handle : '')
const nicknamesText = ref('')
const details = ref('')
const verifyTwitch = ref(false)
const token = ref<string>()
const tried = ref(false)
const sending = ref(false)
const error = ref<string>()
const needsLogin = ref(false)
const created = ref<PrivacyRequestCreated>()
const check = useTemplateRef<InstanceType<typeof TurnstileWidget>>('check')

usePageMeta({ title: () => t('privacy.title'), noindex: () => false })

async function loadConfig() {
  phase.value = 'loading'
  try {
    const config = await publicConfig()
    siteKey.value = config.turnstileSiteKey
    phase.value = config.turnstileSiteKey ? 'form' : 'off'
  } catch (failure) {
    configError.value = failure
    phase.value = 'configFailed'
  }
}
onMounted(() => void loadConfig())

// Back from "Log in with Twitch": what was typed before is still there.
const page = route.fullPath
const draft = readDraft(page)
if (draft) {
  kind.value = draft.kind === PrivacyAccess ? PrivacyAccess : PrivacyErasure
  handlesText.value = draft.handles
  nicknamesText.value = draft.nicknames
  details.value = draft.details
  verifyTwitch.value = draft.verifyTwitch
}

function keepDraft() {
  saveDraft(page, {
    kind: kind.value,
    handles: handlesText.value,
    nicknames: nicknamesText.value,
    details: details.value,
    verifyTwitch: verifyTwitch.value,
  })
}

const parsedHandles = computed(() => parseHandles(handlesText.value))
const nicknames = computed(() => parseNicknames(nicknamesText.value))

const handlesError = computed(() => {
  if (!tried.value) return undefined
  const { handles, invalid } = parsedHandles.value
  if (invalid.length) return t('privacy.handlesInvalid', { list: invalid.join(', ') })
  if (!handles.length) return t('privacy.handlesMissing')
  if (handles.length > MaxHandles) return t('privacy.handlesTooMany', { n: MaxHandles })
  return undefined
})
const nicknamesError = computed(() => {
  if (!tried.value) return undefined
  if (nicknames.value.length > MaxNicknames)
    return t('privacy.nicknamesTooMany', { n: MaxNicknames })
  const long = nicknames.value.find((name) => [...name].length > MaxNicknameRunes)
  return long ? t('privacy.nicknameTooLong', { n: MaxNicknameRunes }) : undefined
})

const link = computed(() =>
  created.value
    ? statusLink(window.location.origin, created.value.id, created.value.statusToken)
    : '',
)
const loginTarget = computed(() => ({ path: '/login', query: { returnTo: route.fullPath } }))

async function submit() {
  tried.value = true
  error.value = undefined
  needsLogin.value = false
  if (handlesError.value || nicknamesError.value || !token.value || sending.value) return
  sending.value = true
  try {
    created.value = await privacyApi.create({
      kind: kind.value,
      handles: parsedHandles.value.handles,
      nicknames: nicknames.value,
      details: details.value.trim(),
      verifyTwitch: verifyTwitch.value,
      turnstileToken: token.value,
    })
    clearDraft()
    phase.value = 'sent'
  } catch (failure) {
    if (isApiError(failure, CodeTurnstileFailed)) error.value = t('report.check.failed')
    else if (isApiError(failure) && failure.status === 401) needsLogin.value = true
    else if (isApiError(failure) && failure.status === 429) error.value = t('privacy.tooMany')
    else error.value = apiErrorMessage(failure, t)
    check.value?.reset()
  } finally {
    sending.value = false
  }
}

async function copy() {
  try {
    await navigator.clipboard.writeText(link.value)
    toast.show({ message: t('privacy.copied'), tone: 'success' })
  } catch {
    toast.show({ message: t('privacy.copyFailed'), tone: 'danger' })
  }
}
</script>

<template>
  <PublicLayout>
    <div class="privacy">
      <header class="privacy__head">
        <h1 class="privacy__title" data-testid="truncation-check">{{ t('privacy.title') }}</h1>
        <p class="privacy__lead">{{ t('privacy.lead') }}</p>
      </header>

      <section class="privacy__facts" :aria-label="t('privacy.factsLabel')">
        <ul>
          <li>{{ t('privacy.facts.noEmail') }}</li>
          <li>{{ t('privacy.facts.kept') }}</li>
          <li>{{ t('privacy.facts.backups') }}</li>
        </ul>
      </section>

      <div v-if="phase === 'loading'" class="privacy__card" aria-busy="true">
        <ASkeleton v-for="n in 4" :key="n" shape="block" height="56px" />
      </div>
      <ABanner v-else-if="phase === 'configFailed'" tone="danger">
        {{ apiErrorMessage(configError, t) }}
        <template #actions>
          <AButton variant="secondary" size="sm" @click="loadConfig">{{
            t('common.retry')
          }}</AButton>
        </template>
      </ABanner>
      <p v-else-if="phase === 'off'" class="privacy__card" data-test="privacy-off">
        {{ t('privacy.off') }}
      </p>

      <section v-else-if="phase === 'sent'" class="privacy__card" data-test="privacy-sent">
        <h2 class="privacy__h2">{{ t('privacy.sentTitle') }}</h2>
        <p>{{ t('privacy.sentBody') }}</p>
        <ABanner tone="warning">{{ t('privacy.onlyOnce') }}</ABanner>
        <div class="privacy__link">
          <AInput
            :model-value="link"
            :label="t('privacy.statusLink')"
            readonly
            data-test="privacy-status-link"
          />
          <AButton variant="secondary" icon-start="link" data-test="privacy-copy" @click="copy">{{
            t('privacy.copy')
          }}</AButton>
        </div>
      </section>

      <form
        v-else
        class="privacy__card privacy__form"
        novalidate
        data-test="privacy-form"
        @submit.prevent="submit"
      >
        <fieldset class="privacy__kinds">
          <legend class="privacy__legend">{{ t('privacy.kind') }}</legend>
          <label
            v-for="value in [PrivacyErasure, PrivacyAccess]"
            :key="value"
            class="privacy__kind"
          >
            <input
              v-model="kind"
              type="radio"
              :name="`${uid}-kind`"
              :value="value"
              :data-test="`privacy-kind-${value}`"
            />
            <span>
              <span class="privacy__kind-title">{{ t(`privacy.kinds.${value}.title`) }}</span>
              <span class="privacy__kind-hint">{{ t(`privacy.kinds.${value}.hint`) }}</span>
            </span>
          </label>
        </fieldset>
        <ATextarea
          v-model="handlesText"
          :label="t('privacy.handles')"
          :hint="t('privacy.handlesHint', { n: MaxHandles })"
          :error="handlesError"
          :rows="2"
          data-test="privacy-handles"
        />
        <ATextarea
          v-model="nicknamesText"
          :label="t('privacy.nicknames')"
          :hint="t('privacy.nicknamesHint', { n: MaxNicknames })"
          :error="nicknamesError"
          :rows="3"
          data-test="privacy-nicknames"
        />
        <ATextarea
          v-model="details"
          :label="t('privacy.details')"
          :hint="t('privacy.detailsHint')"
          :maxlength="MaxDetails"
          show-count
          :rows="4"
          data-test="privacy-details"
        />
        <ACheckbox
          v-model="verifyTwitch"
          :label="t('privacy.verifyTwitch')"
          :description="t('privacy.verifyTwitchHint')"
          card
          data-test="privacy-verify"
        />
        <ABanner v-if="needsLogin" tone="warning" data-test="privacy-login">
          {{ t('privacy.loginFirst') }}
          <template #actions>
            <RouterLink :to="loginTarget" class="privacy__login" @click="keepDraft">{{
              t('privacy.login')
            }}</RouterLink>
          </template>
        </ABanner>
        <TurnstileWidget ref="check" :site-key="siteKey" @token="token = $event" />
        <p v-if="tried && !token" class="privacy__muted">{{ t('report.check.wait') }}</p>
        <ABanner v-if="error" tone="danger" data-test="privacy-error">{{ error }}</ABanner>
        <AButton type="submit" :loading="sending" data-test="privacy-submit">{{
          t('privacy.send')
        }}</AButton>
      </form>

      <section class="privacy__card privacy__untouched">
        <h2 class="privacy__h2">{{ t('privacy.untouchedTitle') }}</h2>
        <p class="privacy__muted">{{ t('privacy.untouched') }}</p>
      </section>
    </div>
  </PublicLayout>
</template>

<style scoped>
.privacy {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  width: 100%;
  max-width: 720px;
  margin: 0 auto;
}

.privacy__head {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.privacy__title {
  font-family: var(--font-display);
  font-size: var(--font-size-5xl);
  font-weight: var(--font-weight-semibold);
}

.privacy__lead,
.privacy__muted {
  color: var(--color-text-2);
}

.privacy__facts ul {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  margin: 0;
  padding-left: var(--space-5);
  color: var(--color-text-2);
}

.privacy__card {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.privacy__h2 {
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
}

.privacy__kinds {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  border: 0;
}

.privacy__legend {
  margin-bottom: var(--space-1);
  font-weight: var(--font-weight-semibold);
}

.privacy__kind {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  min-height: 44px;
  padding: var(--space-2) var(--space-3);
  border: var(--border-width) solid var(--color-border);
  border-radius: var(--radius-md);
  cursor: pointer;
}

.privacy__kind:has(input:checked) {
  border-color: var(--color-accent);
  background: var(--color-accent-soft);
}

.privacy__kind input {
  flex: 0 0 auto;
  width: var(--space-4);
  height: var(--space-4);
  margin-top: var(--space-0-5);
  accent-color: var(--color-accent);
}

.privacy__kind-title {
  display: block;
  font-weight: var(--font-weight-semibold);
}

.privacy__kind-hint {
  display: block;
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.privacy__link {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: var(--space-3);
}

.privacy__link > :first-child {
  flex: 1 1 240px;
  min-width: 0;
}

.privacy__login {
  display: inline-flex;
  align-items: center;
  min-height: 44px;
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-semibold);
}

@media (max-width: 640px) {
  .privacy__title {
    font-size: var(--font-size-3xl);
  }

  /* Leaves the Turnstile check its 300 px at a 360 px wide screen. */
  .privacy__card {
    padding: var(--space-4);
  }
}
</style>
