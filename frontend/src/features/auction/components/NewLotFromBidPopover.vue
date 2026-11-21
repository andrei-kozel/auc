<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AInput, APopover } from '@/shared/ui'
import { MaxLotNameLength, type Bid } from '@/shared/api/contract'

/** "New lot" on a bid card: a lot named after the bid message, editable (M1-02). */
const props = defineProps<{ bid: Bid; busy?: boolean }>()
const emit = defineEmits<{ create: [name: string] }>()

const { t } = useI18n()
const open = ref(false)
const name = ref('')

watch(open, (isOpen) => {
  if (isOpen) {
    // Cut by characters (code points), as the server counts them: never half an emoji.
    const text = (props.bid.message || props.bid.nickname).trim()
    name.value = [...text].slice(0, MaxLotNameLength).join('').trim()
  }
})

function submit(close: () => void) {
  const trimmed = name.value.trim()
  if (!trimmed) return
  close()
  emit('create', trimmed)
}
</script>

<template>
  <APopover v-model:open="open" :label="t('queue.newLot')" :width="300">
    <template #trigger="{ toggle, triggerProps }">
      <AButton
        variant="secondary"
        size="sm"
        icon-start="plus"
        v-bind="triggerProps"
        :soft-disabled="busy"
        data-test="bid-new-lot"
        @click="toggle"
      >
        {{ t('queue.newLot') }}
      </AButton>
    </template>
    <template #default="{ close }">
      <form class="new-lot" data-test="bid-new-lot-form" @submit.prevent="submit(close)">
        <AInput
          v-model="name"
          :label="t('queue.newLotLabel')"
          :maxlength="MaxLotNameLength"
          size="sm"
        />
        <AButton type="submit" size="sm" :disabled="!name.trim()">{{ t('queue.create') }}</AButton>
      </form>
    </template>
  </APopover>
</template>

<style scoped>
.new-lot {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
</style>
