<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AAvatar, APopover } from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import type { Contributor } from '../derive'
import ContributorList from './ContributorList.vue'

/**
 * The viewer who added most and "+N", with a popover of per-person sums (design 1, M1-05). Points
 * the streamer or a moderator added name nobody here (DT-10): with only those the cell is empty,
 * and the list is in the lot's menu. `hideAmounts` masks the sums (per-bid amounts hidden); a
 * viewer without View amounts gets no sums, only nicknames.
 */
const props = defineProps<{ lotName: string; contributors: Contributor[]; hideAmounts?: boolean }>()

const { t } = useI18n()
const fmt = useFormat()
const open = ref(false)

const viewers = computed(() => props.contributors.filter((c) => !c.staff))
const top = computed(() => viewers.value[0])
const more = computed(() => Math.max(0, viewers.value.length - 1))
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
  <span v-if="!contributors.length" class="contrib__none">{{ t('contributors.none') }}</span>
  <APopover
    v-else-if="top"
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
          <strong class="contrib__name" :title="top.nickname">{{ top.nickname }}</strong>
          <span v-if="more > 0" class="contrib__more a-num">{{
            t('contributors.more', { count: more })
          }}</span>
        </span>
      </button>
    </template>
    <div class="contrib__panel">
      <p class="a-text-label">{{ fmt.count('contributors', contributors.length) }}</p>
      <ContributorList :contributors="contributors" :hide-amounts="hideAmounts" />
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
  color: var(--color-text);
  font-weight: var(--font-weight-medium);
  text-overflow: ellipsis;
}

.contrib__more {
  flex: none;
}

/* In a narrow lot table the nickname needs the room of its initials. */
@container lot-table (max-width: 879px) {
  .contrib__avatar {
    display: none;
  }
}

.contrib__panel {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
</style>
