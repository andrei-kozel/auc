<script setup lang="ts">
/**
 * The rollback preview (M4-06, m4-design §8, PD-22): what rolling back to right after #N would
 * change (lots and manual bids that come back or leave, lots that change, the auction's name or
 * type), whose actions it reverts, the channel-point carve-outs (P5: Twitch bids that arrived
 * since go to the queue, refunded ones stay removed), and that the timer and the wheel are not
 * changed. A `blocked` preview cannot be confirmed. Works the same on a phone.
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABanner, AButton, AModal, ASpinner } from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import type { RollbackPreview } from '@/shared/api/generated/dto'

const props = defineProps<{
  toSeq: number
  preview: RollbackPreview | null
  loading: boolean
  error: unknown
  /** The preview replaces one that went out of date. */
  changed: boolean
  busy: boolean
  canConfirm: boolean
}>()
const open = defineModel<boolean>('open', { default: false })
const emit = defineEmits<{ confirm: []; close: []; retry: [] }>()

const { t } = useI18n()
const fmt = useFormat()

const count = (key: string, n: number) => t(key, { n: fmt.num(n) }, n)

/** The changes to lots and manual bids, one line each, only those that happen. */
const changes = computed(() => {
  const p = props.preview
  if (!p) return []
  const out: { key: string; text: string }[] = []
  const add = (key: string, n: number) => {
    if (n > 0) out.push({ key, text: count(`rollback.${key}`, n) })
  }
  add('lotsRestored', p.lotsRestored)
  add('lotsRemoved', p.lotsRemoved)
  add('lotsChanged', p.lotsChanged)
  add('manualBidsRestored', p.manualBidsRestored)
  add('manualBidsRemoved', p.manualBidsRemoved)
  if (p.metaChanged) out.push({ key: 'metaChanged', text: t('rollback.metaChanged') })
  if (p.queueChanged && out.length === 0 && p.requeued === 0 && p.keptRemoved === 0) {
    out.push({ key: 'queueChanged', text: t('rollback.queueChanged') })
  }
  return out
})

/** Nothing would change (a rollback right after another one to the same point). */
const nothing = computed(
  () =>
    !!props.preview &&
    changes.value.length === 0 &&
    !props.preview.queueChanged &&
    props.preview.requeued === 0 &&
    props.preview.keptRemoved === 0,
)

const people = computed(() =>
  (props.preview?.people ?? []).map((name) => name || t('log.deletedUser')).join(', '),
)

function onOpen(value: boolean) {
  open.value = value
  if (!value) emit('close')
}
</script>

<template>
  <AModal
    :open="open"
    :title="t('rollback.title', { seq: toSeq })"
    :close-label="t('rollback.close')"
    size="md"
    icon="reset"
    icon-tone="warning"
    :persistent="busy"
    @update:open="onOpen"
  >
    <div class="rollback" data-test="rollback-dialog">
      <p class="rollback__text">{{ t('rollback.intro', { seq: toSeq }) }}</p>

      <ABanner v-if="changed" tone="warning" compact data-test="rollback-changed">
        {{ t('rollback.changed') }}
      </ABanner>

      <div v-if="loading" class="rollback__loading" aria-live="polite">
        <ASpinner :label="t('rollback.loading')" />
      </div>

      <ABanner v-else-if="error" tone="danger" data-test="rollback-failed">
        {{ t('rollback.failed') }} {{ apiErrorMessage(error, t) }}
        <template #actions>
          <AButton variant="secondary" size="sm" @click="emit('retry')">
            {{ t('common.retry') }}
          </AButton>
        </template>
      </ABanner>

      <template v-else-if="preview">
        <p v-if="nothing" class="rollback__text" data-test="rollback-nothing">
          {{ t('rollback.nothing') }}
        </p>
        <ul v-else class="rollback__list" data-test="rollback-changes">
          <li v-for="c in changes" :key="c.key" :data-test="`rollback-${c.key}`">{{ c.text }}</li>
          <li v-if="preview.requeued" data-test="rollback-requeued">
            {{ count('rollback.requeued', preview.requeued) }}
          </li>
          <li v-if="preview.keptRemoved" data-test="rollback-keptRemoved">
            {{ count('rollback.keptRemoved', preview.keptRemoved) }}
          </li>
        </ul>
        <p v-if="people" class="rollback__text" data-test="rollback-people">
          {{ t('rollback.people', { names: people }) }}
        </p>
        <p class="rollback__note" data-test="rollback-timer">{{ t('rollback.timerKept') }}</p>
        <ABanner v-if="preview.blocked" tone="danger" compact data-test="rollback-blocked">
          {{ t(`rollback.blocked.${preview.blocked}`) }}
        </ABanner>
      </template>

      <div class="rollback__actions">
        <AButton variant="ghost" :disabled="busy" @click="onOpen(false)">
          {{ t('rollback.cancel') }}
        </AButton>
        <AButton
          variant="danger"
          :loading="busy"
          :disabled="!canConfirm || nothing"
          data-test="rollback-confirm"
          @click="emit('confirm')"
        >
          {{ t('rollback.confirm', { seq: toSeq }) }}
        </AButton>
      </div>
    </div>
  </AModal>
</template>

<style scoped>
.rollback {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.rollback__text,
.rollback__note {
  margin: 0;
}

.rollback__note {
  color: var(--color-text-2);
}

.rollback__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  margin: 0;
  padding-left: var(--space-5);
}

.rollback__loading {
  display: flex;
  justify-content: center;
}

.rollback__actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: var(--space-2);
}
</style>
