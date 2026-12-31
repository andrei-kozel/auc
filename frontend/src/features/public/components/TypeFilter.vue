<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { AChip } from '@/shared/ui'
import { BuiltinAuctionTypes } from '@/shared/api/contract'

/**
 * Auction type filter: "All" plus the built-in types (custom types have no public list to pick
 * from). `''` means all types.
 */
defineProps<{ label: string }>()
const model = defineModel<string>({ required: true })
const { t } = useI18n()
</script>

<template>
  <div class="type-filter" role="group" :aria-label="label">
    <AChip :pressed="model === ''" data-test="type-all" @toggle="model = ''">{{
      t('public.filters.allTypes')
    }}</AChip>
    <AChip
      v-for="type in BuiltinAuctionTypes"
      :key="type"
      :type="type"
      :pressed="model === type"
      :data-test="`type-${type}`"
      @toggle="model = model === type ? '' : type"
      >{{ t(`auctionTypes.${type}`) }}</AChip
    >
  </div>
</template>

<style scoped>
/* One row that slides sideways when it does not fit. The edge fades out over the padding, so the
   last chip is clear of it once the row is at its end; the rest leaves room for focus rings. */
.type-filter {
  --edge: var(--space-6);
  position: relative;
  display: flex;
  gap: var(--space-2);
  margin: calc(var(--space-1) * -1);
  padding: var(--space-1);
  padding-inline-end: var(--edge);
  overflow-x: auto;
  scrollbar-width: none;
  mask-image: linear-gradient(to left, transparent, #000 var(--edge));
}

.type-filter > * {
  flex: none;
}
</style>
