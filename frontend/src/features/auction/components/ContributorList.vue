<script setup lang="ts">
import { AAvatar } from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import type { Contributor } from '../derive'

/**
 * Everyone who added to a lot with their sums: in a popover of the table, a sheet on a phone.
 * `hideAmounts` masks the sums.
 */
defineProps<{ contributors: Contributor[]; hideAmounts?: boolean }>()
const fmt = useFormat()
</script>

<template>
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
</template>

<style scoped>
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
