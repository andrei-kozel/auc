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
.type-filter {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}
</style>
