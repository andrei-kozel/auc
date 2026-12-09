<script setup lang="ts">
import { computed, ref, useId, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { ABanner, AButton, AModal, ASelect, ASkeleton, ATextarea } from '@/shared/ui'
import { api, isApiError } from '@/shared/api/http'
import {
  CodeTurnstileFailed,
  ReportImpersonation,
  ReportOffensive,
  ReportOther,
  type ReportCreate,
  type ReportCreated,
} from '@/shared/api/generated/dto'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import type { ReportTarget } from '@/features/public/report'
import { publicConfig } from './config'
import TurnstileWidget from './components/TurnstileWidget.vue'

/**
 * Report a public page, auction, lot or nickname (M5-07, m5-design §6.1). Personal data is not
 * a category: "This is about my personal data" leads to the privacy request form instead.
 * Submits `POST /api/v1/reports` with a Turnstile token; the site key comes from
 * `GET /api/public/config` (empty: reports are switched off).
 */
const props = defineProps<{ handle: string; target: ReportTarget }>()
const open = defineModel<boolean>('open', { required: true })
const { t, locale } = useI18n()
const uid = useId()

const MaxMessage = 1000
const categories = [ReportOffensive, ReportImpersonation, ReportOther] as const

type Phase = 'loading' | 'configFailed' | 'off' | 'form' | 'sent'
const phase = ref<Phase>('loading')
const siteKey = ref('')
const configError = ref<unknown>()

const about = ref('lot')
const category = ref<string>()
const message = ref('')
const token = ref<string>()
const sending = ref(false)
const error = ref<string>()
const tried = ref(false)
const check = useTemplateRef<InstanceType<typeof TurnstileWidget>>('check')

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

watch(
  open,
  (isOpen) => {
    if (!isOpen) return
    about.value = 'lot'
    category.value = undefined
    message.value = ''
    token.value = undefined
    error.value = undefined
    tried.value = false
    void loadConfig()
  },
  { immediate: true },
)

const targetLine = computed(() => {
  const target = props.target
  switch (target.kind) {
    case 'lot':
      return t('report.target.lot', { name: target.text ?? '' })
    case 'nickname':
      return t('report.target.nickname', { name: target.text ?? '' })
    case 'auction':
      return t('report.target.auction', { name: target.text ?? '' })
    case 'live':
      return t('report.target.live', { handle: props.handle })
    default:
      return t('report.target.page', { handle: props.handle })
  }
})

/** A lot's report can point at the lot name or at one of its nicknames instead. */
const aboutOptions = computed(() => {
  const target = props.target
  if (target.kind !== 'lot' || !target.nicknames?.length) return []
  return [
    { value: 'lot', label: t('report.about.lot', { name: target.text ?? '' }) },
    ...target.nicknames.map((name) => ({
      value: `nickname:${name}`,
      label: t('report.about.nickname', { name }),
    })),
  ]
})

const categoryError = computed(() =>
  tried.value && !category.value ? t('report.categoryMissing') : undefined,
)

function body(): ReportCreate {
  const target = props.target
  const nickname = about.value.startsWith('nickname:') ? about.value.slice(9) : undefined
  return {
    handle: props.handle,
    targetKind: nickname ? 'nickname' : target.kind,
    ...(target.auctionId ? { auctionId: target.auctionId } : {}),
    ...(target.lotNumber !== undefined ? { lotNumber: target.lotNumber } : {}),
    ...((nickname ?? target.text) ? { targetText: nickname ?? target.text } : {}),
    category: category.value ?? ReportOther,
    message: message.value.trim(),
    locale: locale.value,
    turnstileToken: token.value ?? '',
  }
}

async function submit() {
  tried.value = true
  error.value = undefined
  if (!category.value || !token.value || sending.value) return
  sending.value = true
  try {
    await api.post<ReportCreated>('/api/v1/reports', body())
    phase.value = 'sent'
  } catch (failure) {
    if (isApiError(failure, CodeTurnstileFailed)) error.value = t('report.check.failed')
    else if (isApiError(failure) && (failure.status === 429 || failure.code === 'busy'))
      error.value = t('report.tooMany')
    else error.value = apiErrorMessage(failure, t)
    // A token is good for one try only.
    check.value?.reset()
  } finally {
    sending.value = false
  }
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('report.title')"
    :description="phase === 'form' ? targetLine : undefined"
    :close-label="t('report.close')"
    icon="flag"
    :persistent="sending"
    size="md"
  >
    <div v-if="phase === 'loading'" class="report__loading" aria-busy="true">
      <ASkeleton v-for="n in 3" :key="n" shape="block" height="48px" />
    </div>
    <ABanner v-else-if="phase === 'configFailed'" tone="danger" data-test="report-config-failed">
      {{ apiErrorMessage(configError, t) }}
      <template #actions>
        <AButton variant="secondary" size="sm" @click="loadConfig">{{ t('common.retry') }}</AButton>
      </template>
    </ABanner>
    <p v-else-if="phase === 'off'" class="report__text" data-test="report-off">
      {{ t('report.off') }}
    </p>
    <div v-else-if="phase === 'sent'" class="report__sent" role="status" data-test="report-sent">
      <p class="report__sent-title">{{ t('report.sentTitle') }}</p>
      <p class="report__text">{{ t('report.sentBody') }}</p>
    </div>
    <form
      v-else
      :id="`${uid}-form`"
      class="report"
      novalidate
      data-test="report-form"
      @submit.prevent="submit"
    >
      <ASelect
        v-if="aboutOptions.length"
        v-model="about"
        :options="aboutOptions"
        :label="t('report.about.label')"
        data-test="report-about"
      />
      <fieldset
        class="report__categories"
        :aria-describedby="categoryError ? `${uid}-category-error` : undefined"
      >
        <legend class="report__legend">{{ t('report.category') }}</legend>
        <label v-for="value in categories" :key="value" class="report__category">
          <input
            v-model="category"
            type="radio"
            :name="`${uid}-category`"
            :value="value"
            :data-test="`report-category-${value}`"
          />
          <span>
            <span class="report__category-title">{{ t(`report.categories.${value}.title`) }}</span>
            <span class="report__category-hint">{{ t(`report.categories.${value}.hint`) }}</span>
          </span>
        </label>
        <p v-if="categoryError" :id="`${uid}-category-error`" class="report__error">
          {{ categoryError }}
        </p>
      </fieldset>
      <p class="report__privacy">
        <RouterLink
          :to="{ path: '/privacy', query: { handle } }"
          data-test="report-privacy"
          @click="open = false"
          >{{ t('report.personalData') }}</RouterLink
        >
      </p>
      <ATextarea
        v-model="message"
        :label="t('report.message')"
        :hint="t('report.messageHint')"
        :maxlength="MaxMessage"
        show-count
        :rows="4"
        data-test="report-message"
      />
      <TurnstileWidget ref="check" :site-key="siteKey" @token="token = $event" />
      <p v-if="tried && !token" class="report__text">{{ t('report.check.wait') }}</p>
      <ABanner v-if="error" tone="danger" data-test="report-error">{{ error }}</ABanner>
    </form>
    <template #footer>
      <AButton v-if="phase !== 'form'" variant="secondary" @click="open = false">{{
        t('report.close')
      }}</AButton>
      <template v-else>
        <AButton variant="ghost" :disabled="sending" @click="open = false">{{
          t('report.cancel')
        }}</AButton>
        <AButton type="submit" :form="`${uid}-form`" :loading="sending" data-test="report-submit">{{
          t('report.send')
        }}</AButton>
      </template>
    </template>
  </AModal>
</template>

<style scoped>
.report,
.report__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.report__text {
  color: var(--color-text-2);
}

.report__sent {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.report__sent-title {
  font-weight: var(--font-weight-semibold);
}

.report__categories {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  border: 0;
}

.report__legend {
  margin-bottom: var(--space-1);
  font-weight: var(--font-weight-semibold);
}

.report__category {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  min-height: 44px;
  padding: var(--space-2) var(--space-3);
  border: var(--border-width) solid var(--color-border);
  border-radius: var(--radius-md);
  cursor: pointer;
}

.report__category:has(input:checked) {
  border-color: var(--color-accent);
  background: var(--color-accent-soft);
}

.report__category input {
  flex: 0 0 auto;
  width: var(--space-4);
  height: var(--space-4);
  margin-top: var(--space-0-5);
  accent-color: var(--color-accent);
}

.report__category-title {
  display: block;
  font-weight: var(--font-weight-semibold);
}

.report__category-hint {
  display: block;
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.report__error {
  color: var(--color-danger);
  font-size: var(--font-size-sm);
}

.report__privacy a {
  display: inline-flex;
  align-items: center;
  min-height: 44px;
  color: var(--color-accent-fg);
}
</style>
