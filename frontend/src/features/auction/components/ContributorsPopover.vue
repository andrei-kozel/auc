<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AAvatar, APopover } from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import type { Contributor } from '../derive'

/**
 * "by {top} +N" with a popover of per-person sums (design 1, M1-05). `hideAmounts` masks the sums
 * (per-bid amounts hidden); a viewer without View amounts gets no sums, only nicknames.
 */
const props = defineProps<{ lotName: string; contributors: Contributor[]; hideAmounts?: boolean }>()

const { t } = useI18n()
const fmt = useFormat()
const open = ref(false)

const top = computed(() => props.contributors[0])
const more = computed(() => Math.max(0, props.contributors.length - 1))
const triggerLabel = computed(() =>
  more.value > 0
    ? t('contributors.open', {
        name: props.lotName,
        top: top.value?.nickname ?? '',
        more: more.value,
      })
    : t('contributors.openOne', { name: props.lotName, top: top.value?.nickname ?? '' }),
)
</script>

<template>
  <span v-if="!top" class="contrib__none">{{ t('contributors.none') }}</span>
  <APopover
    v-else
    v-model:open="open"
    :label="t('contributors.label', { name: lotName })"
    :width="280"
  >
    <template #trigger="{ toggle, triggerProps }">
      <button
        type="button"
        class="contrib__trigger"
        v-bind="triggerProps"
        :aria-label="triggerLabel"
        data-test="contributors"
        @click="toggle"
      >
        <AAvatar :name="top.nickname" size="xs" tone="soft" decorative class="contrib__avatar" />
        <span class="contrib__by">
          <i18n-t keypath="contributors.by" tag="span" scope="global" class="contrib__name">
            <template #name>
              <strong class="contrib__top">{{ top.nickname }}</strong>
            </template>
          </i18n-t>
          <span v-if="more > 0" class="contrib__more a-num">{{
            t('contributors.more', { count: more })
          }}</span>
        </span>
      </button>
    </template>
    <div class="contrib__panel">
      <p class="a-text-label">{{ fmt.count('contributors', contributors.length) }}</p>
      <ul class="contrib__list" data-test="contributors-list">
        <li v-for="c in contributors" :key="c.participantId" class="contrib__item">
          <AAvatar :name="c.nickname" size="xs" tone="soft" decorative />
          <span class="contrib__nick">{{ c.nickname }}</span>
          <!-- No sum without View amounts (m4-design §6.3): the nickname alone. -->
          <span
            v-if="c.amount !== undefined"
            class="contrib__amount a-num"
            :class="{ 'a-hidden-amount': hideAmounts }"
            >{{ fmt.amount(c.amount, hideAmounts) }}</span
          >
        </li>
      </ul>
    </div>
  </APopover>
</template>

<style scoped>
.contrib__none {
  color: var(--color-text-3);
  font-size: var(--font-size-md);
}

.contrib__trigger {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  max-width: 100%;
  min-width: 0;
  min-height: 24px;
  padding: var(--space-0-5) var(--space-1);
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--color-text-2);
  font-size: var(--font-size-md);
  text-align: left;
  cursor: pointer;
}

.contrib__trigger:hover {
  background: var(--color-surface-2);
}

@media (pointer: coarse) {
  .contrib__trigger {
    min-height: var(--touch-target-min);
  }
}

.contrib__by {
  display: inline-flex;
  gap: var(--space-1);
  min-width: 0;
  white-space: nowrap;
}

/* A long nickname ends in an ellipsis; "+2" after it always stays. */
.contrib__name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}

.contrib__more {
  flex: none;
}

/* In the narrowest lot table the nickname needs the room of its initials. */
@container lot-table (max-width: 799px) {
  .contrib__avatar {
    display: none;
  }
}

.contrib__top {
  color: var(--color-text);
  font-weight: var(--font-weight-medium);
}

.contrib__panel {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.contrib__list {
  display: flex;
  flex-direction: column;
  max-height: 320px;
  margin: 0;
  padding: 0;
  position: relative;
  overflow-y: auto;
  list-style: none;
}

.contrib__item {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-height: var(--control-height-sm);
}

.contrib__nick {
  flex: 1 1 auto;
  min-width: 0;
  overflow-wrap: anywhere;
  font-size: var(--font-size-md);
}

.contrib__amount {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
}
</style>
