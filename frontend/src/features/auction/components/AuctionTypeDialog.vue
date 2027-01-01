<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { AButton, AModal, ASelect } from '@/shared/ui'
import type { useAuctionHeader } from '../useAuctionHeader'

/** The auction's type, changed from the header's "⋯", where there is no room for its chip. */
const props = defineProps<{ header: ReturnType<typeof useAuctionHeader> }>()
const open = defineModel<boolean>('open', { default: false })

const { t } = useI18n()
const draft = props.header.draftType

async function save() {
  if (await props.header.applyType()) open.value = false
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('topBar.changeType')"
    :close-label="t('tableTools.close')"
    size="sm"
    initial-focus="select"
  >
    <form class="type-dialog" data-test="auction-type-form" @submit.prevent="save">
      <ASelect v-model="draft" :label="t('topBar.typeLabel')" :options="header.typeOptions.value" />
      <AButton type="submit" block :loading="header.typeBusy.value">
        {{ t('topBar.applyType') }}
      </AButton>
    </form>
  </AModal>
</template>

<style scoped>
.type-dialog {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
</style>
