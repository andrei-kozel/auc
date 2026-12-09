<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AInput, AModal, ASegmented, useToast } from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import { CodeRateLimited, LimitInvites } from '@/shared/api/generated/dto'
import { CodeLimit } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { useModeratorsStore } from '../store'
import { invitePresets, presetPermissions, type InvitePreset } from '../presets'

/**
 * Creates an invite link (M4-01). The link is held only in this component while the dialog is
 * open and dropped when it closes: the server never shows it again.
 */
const open = defineModel<boolean>('open', { default: false })

/** The most open invites the server allows at once (m4-design §3). */
const maxOpenInvites = 10
/** The most invites a streamer may create in 24 hours (`moderators.MaxInvitesPerDay`). */
const maxInvitesPerDay = 20
/**
 * The daily cap is the only 429 that asks to wait an hour or more (Retry-After: 3600); the
 * request limiters ask for seconds. A countdown in seconds would be noise there.
 */
const dailyCapRetryAfter = 3600

const { t } = useI18n()
const fmt = useFormat()
const toast = useToast()
const store = useModeratorsStore()

const preset = ref<InvitePreset>('helper')
const url = ref('')
/** The created invite's expiry: the server's TTL (24 h in production, shorter in dev). */
const expiresAt = ref('')
const now = ref(Date.now())
let clock: ReturnType<typeof setInterval> | undefined
const busy = ref(false)
const error = ref('')
const field = ref<{ focus: () => void } | null>(null)

function stopClock() {
  if (clock !== undefined) {
    clearInterval(clock)
    clock = undefined
  }
}

watch(
  () => open.value && Boolean(url.value),
  (active) => {
    stopClock()
    if (!active) return
    now.value = Date.now()
    clock = setInterval(() => {
      now.value = Date.now()
    }, 15_000)
  },
)

onBeforeUnmount(stopClock)

const presetOptions = computed(() =>
  invitePresets.map((value) => ({ value, label: t(`moderators.presets.${value}`) })),
)
const permissions = computed(() => presetPermissions[preset.value])

watch(open, (isOpen) => {
  if (isOpen) return
  preset.value = 'helper'
  url.value = ''
  expiresAt.value = ''
  error.value = ''
  busy.value = false
})

function errorText(err: unknown): string {
  if (isApiError(err, CodeLimit) && err.limit === LimitInvites)
    return t('moderators.errors.limit', { max: maxOpenInvites })
  if (isApiError(err, CodeRateLimited) || (isApiError(err) && err.status === 429)) {
    if (err.retryAfter !== undefined && err.retryAfter >= dailyCapRetryAfter)
      return t('moderators.errors.dailyCap', { max: maxInvitesPerDay })
    return err.retryAfter
      ? t('moderators.errors.rateLimited', { seconds: Math.ceil(err.retryAfter) })
      : t('moderators.errors.rateLimitedSoon')
  }
  return t('moderators.errors.generic')
}

async function create() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const created = await store.create(preset.value)
    expiresAt.value = created.invite.expiresAt
    url.value = created.url
    // The Create button just unmounted with focus on it: bring focus to the link.
    await nextTick()
    field.value?.focus()
  } catch (err) {
    error.value = errorText(err)
  } finally {
    busy.value = false
  }
}

/** Focusing the link selects all of it (so Ctrl+C copies it). */
function selectOnFocus(event: FocusEvent) {
  ;(event.target as HTMLInputElement).select()
}

async function copy() {
  try {
    await navigator.clipboard.writeText(url.value)
    toast.show({ message: t('moderators.dialog.copied'), tone: 'success' })
  } catch {
    field.value?.focus()
    toast.show({ message: t('moderators.dialog.copyManually'), tone: 'danger' })
  }
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('moderators.dialog.title')"
    :close-label="t('moderators.dialog.close')"
    :persistent="busy"
    initial-focus="[role='radio'][tabindex='0'], [data-test='invite-url']"
  >
    <div class="invite-dialog">
      <template v-if="!url">
        <div class="invite-dialog__group">
          <span class="a-text-small invite-dialog__label">{{ t('moderators.dialog.preset') }}</span>
          <ASegmented
            v-model="preset"
            :options="presetOptions"
            :label="t('moderators.dialog.preset')"
            block
          />
        </div>
        <p class="invite-dialog__desc">
          {{ t(`moderators.presetDescriptions.${preset}`) }}
        </p>
        <div class="invite-dialog__group">
          <span class="a-text-small invite-dialog__label">{{
            t('moderators.dialog.permissions')
          }}</span>
          <ul class="invite-dialog__perms">
            <li v-for="name in permissions" :key="name">
              {{ t(`moderators.permissions.${name}`) }}
            </li>
          </ul>
        </div>
        <p v-if="error" class="invite-dialog__error" role="alert">{{ error }}</p>
      </template>
      <template v-else>
        <div class="invite-dialog__link">
          <AInput
            ref="field"
            :model-value="url"
            :label="t('moderators.dialog.linkLabel')"
            readonly
            data-test="invite-url"
            @focus="selectOnFocus"
          />
          <AButton variant="secondary" data-test="invite-copy" @click="copy">{{
            t('moderators.dialog.copy')
          }}</AButton>
        </div>
        <p class="invite-dialog__warning" data-test="invite-warning">
          {{ t('moderators.dialog.warning', { when: fmt.relative(expiresAt, now) }) }}
        </p>
        <p class="a-text-small invite-dialog__hint">{{ t('moderators.dialog.shownOnce') }}</p>
      </template>
    </div>
    <template #footer="{ close }">
      <AButton v-if="url" data-test="invite-done" @click="close">{{
        t('moderators.dialog.done')
      }}</AButton>
      <AButton :loading="busy" data-test="invite-create" v-else @click="create">{{
        t('moderators.dialog.create')
      }}</AButton>
    </template>
  </AModal>
</template>

<style scoped>
.invite-dialog {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.invite-dialog__group {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.invite-dialog__label {
  color: var(--color-text-2);
  font-weight: var(--font-weight-medium);
}

.invite-dialog__perms {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  padding: 0;
  list-style: none;
}

.invite-dialog__perms li {
  padding: var(--space-1) var(--space-2-5);
  border-radius: var(--radius-pill);
  background: var(--color-surface-2);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.invite-dialog__link {
  display: flex;
  align-items: flex-end;
  gap: var(--space-2);
}

.invite-dialog__link > :first-child {
  flex: 1 1 auto;
  min-width: 0;
}

.invite-dialog__desc {
  color: var(--color-text-2);
}

.invite-dialog__error {
  color: var(--color-danger);
}

.invite-dialog__warning {
  padding: var(--space-3);
  border-radius: var(--radius-md);
  background: var(--color-warning-soft);
}

.invite-dialog__hint {
  color: var(--color-text-2);
}
</style>
