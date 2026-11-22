<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABanner, AButton, AModal, ASkeleton, useToast } from '@/shared/ui'
import { SettleModes, type SettleGroupSummary, type SettleMode } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { useSettingsStore } from '@/features/settings/store'
import { commandErrorMessage } from '@/features/auction/commandErrors'
import { modeTotals, useSettleStore } from '../settle'

/**
 * End-of-auction settle dialog (M3-05, m3-design §6.6, §8): four modes with what each accepts
 * and refunds, the open redemptions per group with the biggest contributor, "Accept all"
 * preselected, dismissible. Amounts follow Hide amounts.
 */
const { t } = useI18n()
const fmt = useFormat()
const toast = useToast()
const store = useSettleStore()
const settings = useSettingsStore()
const uid = useId()

const hideAmounts = computed(() => settings.effectiveHideAmounts)
const preview = computed(() => store.preview)
const mode = ref<SettleMode>('acceptAll')

// Every opening starts from "Accept all" (decided, §11 decision 4) — also when the dialog,
// still open, switches to another auction (review L29).
watch([() => store.open, () => store.target?.auctionId], ([open]) => {
  if (open) mode.value = 'acceptAll'
})

/**
 * Another dialog is open (the wheel's winner dialog right after a wheel end): wait for it to
 * close, then open on top. Opening under it let focus fall outside both when it closed (QA-7).
 */
const othersOpen = ref(false)
let observer: MutationObserver | undefined

function countOthers() {
  othersOpen.value = [...document.querySelectorAll('[role="dialog"][aria-modal="true"]')].some(
    (panel) => !panel.querySelector('[data-test="settle-dialog"]'),
  )
}

watch(
  () => store.open,
  (wanted) => {
    observer?.disconnect()
    observer = undefined
    if (!wanted || typeof MutationObserver === 'undefined') {
      othersOpen.value = false
      return
    }
    countOthers()
    observer = new MutationObserver(countOthers)
    observer.observe(document.body, { childList: true, subtree: true })
  },
  { immediate: true },
)
onBeforeUnmount(() => observer?.disconnect())

const open = computed({
  get: () => store.open && !othersOpen.value,
  set: (value: boolean) => {
    if (!value) store.dismiss()
  },
})

const points = (value: number) => fmt.amount(value, hideAmounts.value)

const modes = computed(() => {
  const current = preview.value
  if (!current) return []
  return SettleModes.map((value) => {
    const totals = modeTotals(current, value)
    const disabled = value === 'refundAllExceptWinner' && !current.hasWinner
    const counts = !totals
      ? ''
      : hideAmounts.value
        ? t('settleRedemptions.countsHidden', {
            accepted: fmt.num(totals.accepted),
            refunded: fmt.num(totals.refunded),
          })
        : t('settleRedemptions.counts', {
            accepted: fmt.num(totals.accepted),
            acceptedPoints: fmt.num(totals.acceptedAmount),
            refunded: fmt.num(totals.refunded),
            refundedPoints: fmt.num(totals.refundedAmount),
          })
    return {
      value,
      label: t(`settleRedemptions.modes.${value}`),
      hint: disabled ? t('settleRedemptions.noWinner') : t(`settleRedemptions.hints.${value}`),
      counts,
      disabled,
    }
  })
})

// The chosen mode became impossible (cannot normally happen): fall back to the default.
watch(modes, (list) => {
  if (list.find((m) => m.value === mode.value)?.disabled) mode.value = 'acceptAll'
})

const groupOrder = ['winner', 'first', 'other']
const rank = (group: string) => {
  const index = groupOrder.indexOf(group)
  return index === -1 ? groupOrder.length : index
}
/** A group this client does not know (a newer server) reads as "Other lots" (review N4). */
const groupLabel = (group: string) =>
  t(`settleRedemptions.groups.${groupOrder.includes(group) ? group : 'other'}`)
const groups = computed<SettleGroupSummary[]>(() =>
  (preview.value?.groups ?? [])
    .filter((g) => g.count > 0)
    .sort((a, b) => rank(a.group) - rank(b.group)),
)

function groupLine(group: SettleGroupSummary): string {
  const n = fmt.num(group.count)
  return hideAmounts.value
    ? t('settleRedemptions.groupLineHidden', { n }, group.count)
    : t('settleRedemptions.groupLine', { n, points: points(group.amount) }, group.count)
}

function topLine(group: SettleGroupSummary): string | undefined {
  if (!group.topNickname) return undefined
  return hideAmounts.value
    ? t('settleRedemptions.topHidden', { nickname: group.topNickname })
    : t('settleRedemptions.top', {
        nickname: group.topNickname,
        points: points(group.topAmount ?? 0),
      })
}

async function settle() {
  if (store.settling) return
  try {
    const result = await store.settle(mode.value)
    const parts = [
      t('settleRedemptions.settled', {
        accepted: fmt.num(result.accepted),
        refunded: fmt.num(result.refunded),
      }),
    ]
    if (result.remaining > 0)
      parts.push(
        t('settleRedemptions.remaining', { n: fmt.num(result.remaining) }, result.remaining),
      )
    toast.show({ message: parts.join(' '), tone: 'success' })
  } catch (error) {
    toast.show({ message: commandErrorMessage(error, t, undefined, fmt.num), tone: 'danger' })
  }
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('settleRedemptions.title')"
    :close-label="t('settleRedemptions.close')"
    icon="coins"
    size="md"
    :persistent="store.settling"
  >
    <div class="settle" data-test="settle-dialog">
      <div
        v-if="store.status === 'loading'"
        aria-busy="true"
        :aria-label="t('settleRedemptions.loading')"
        class="settle__loading"
      >
        <ASkeleton v-for="n in 4" :key="n" shape="block" height="52px" />
      </div>
      <ABanner v-else-if="store.status === 'error' && !preview" tone="danger" compact>
        {{ t('settleRedemptions.loadFailed') }}
        <template #actions>
          <AButton variant="secondary" size="sm" data-test="settle-retry" @click="store.retry()">{{
            t('common.retry')
          }}</AButton>
        </template>
      </ABanner>

      <form v-else-if="preview" class="settle__form" @submit.prevent="settle">
        <p class="settle__description a-num" data-test="settle-description">
          {{ t('settleRedemptions.description', { n: fmt.num(preview.count) }, preview.count) }}
        </p>

        <fieldset class="settle__modes">
          <legend class="a-visually-hidden">{{ t('settleRedemptions.legend') }}</legend>
          <label
            v-for="option in modes"
            :key="option.value"
            class="settle__mode"
            :class="{
              'settle__mode--on': mode === option.value,
              'settle__mode--disabled': option.disabled,
            }"
            :data-test="`settle-mode-${option.value}`"
          >
            <input
              v-model="mode"
              type="radio"
              class="settle__radio"
              :name="`${uid}-mode`"
              :value="option.value"
              :disabled="option.disabled || store.settling"
              :aria-describedby="`${uid}-${option.value}`"
            />
            <span class="settle__mode-text">
              <span class="settle__mode-title">{{ option.label }}</span>
              <span :id="`${uid}-${option.value}`" class="settle__mode-hint">
                {{ option.hint }}
                <span
                  v-if="!option.disabled && option.counts"
                  class="settle__counts a-num"
                  data-test="settle-counts"
                  >{{ option.counts }}</span
                >
              </span>
            </span>
          </label>
        </fieldset>

        <div v-if="groups.length" class="settle__groups">
          <p class="settle__groups-title">{{ t('settleRedemptions.groupsTitle') }}</p>
          <ul>
            <li
              v-for="group in groups"
              :key="group.group"
              class="settle__group a-num"
              :data-test="`settle-group-${group.group}`"
            >
              <strong>{{ groupLabel(group.group) }}</strong>
              <span>{{ groupLine(group) }}</span>
              <span v-if="topLine(group)" class="settle__muted">{{ topLine(group) }}</span>
            </li>
          </ul>
        </div>

        <p
          v-if="preview.count > preview.limit"
          class="settle__muted a-num"
          data-test="settle-limit"
        >
          {{ t('settleRedemptions.overLimit', { limit: fmt.num(preview.limit) }) }}
        </p>
        <p class="settle__final" role="note">{{ t('settleRedemptions.final') }}</p>

        <div class="settle__actions">
          <AButton
            variant="ghost"
            :disabled="store.settling"
            data-test="settle-later"
            @click="store.dismiss()"
          >
            {{ t('settleRedemptions.later') }}
          </AButton>
          <AButton type="submit" :loading="store.settling" data-test="settle-submit">
            {{ t('settleRedemptions.settle') }}
          </AButton>
        </div>
      </form>
    </div>
  </AModal>
</template>

<style scoped>
.settle,
.settle__form,
.settle__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.settle__description {
  color: var(--color-text-2);
}

.settle__modes {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  border: 0;
}

.settle__mode {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-3-5);
  border: var(--border-width-strong) solid var(--color-border);
  border-radius: var(--radius-md);
  cursor: pointer;
}

.settle__mode--on {
  border-color: var(--color-accent);
  background: var(--color-accent-soft);
}

.settle__mode--disabled {
  cursor: not-allowed;
  opacity: 0.6;
}

.settle__radio {
  flex: none;
  margin-top: var(--space-0-5);
  accent-color: var(--color-accent);
}

.settle__mode-text {
  display: flex;
  flex-direction: column;
  gap: var(--space-0-5);
}

.settle__mode-title {
  font-weight: var(--font-weight-semibold);
}

.settle__mode-hint,
.settle__muted {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.settle__counts {
  display: block;
  color: var(--color-text);
  font-weight: var(--font-weight-semibold);
}

.settle__groups {
  padding: var(--space-3) var(--space-3-5);
  border-radius: var(--radius-md);
  background: var(--color-surface-2);
}

.settle__groups-title {
  margin-bottom: var(--space-1-5);
  font-weight: var(--font-weight-semibold);
}

.settle__groups ul {
  display: flex;
  flex-direction: column;
  gap: var(--space-1-5);
  margin: 0;
  padding: 0;
  list-style: none;
}

.settle__group {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1) var(--space-3);
  font-size: var(--font-size-md);
  overflow-wrap: anywhere;
}

.settle__final {
  padding: var(--space-2-5) var(--space-3-5);
  border-radius: var(--radius-md);
  background: var(--color-warning-soft);
  color: var(--color-warning);
  font-weight: var(--font-weight-semibold);
}

.settle__actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: var(--space-2);
}
</style>
