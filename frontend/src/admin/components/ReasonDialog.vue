<script setup lang="ts">
import { computed, ref, watch } from 'vue'

import { ABanner, AButton, AModal, ATextarea } from '@/shared/ui'

/**
 * Asks for the reason every admin write needs (1–500 characters; stored in admin_audit).
 * `run` performs the action; its error is shown and the dialog stays open.
 */
const props = withDefaults(
  defineProps<{
    title: string
    description?: string
    confirmLabel?: string
    danger?: boolean
    run: (reason: string) => Promise<void>
  }>(),
  { description: undefined, confirmLabel: 'Confirm' },
)

const open = defineModel<boolean>('open', { default: false })
const emit = defineEmits<{ done: [] }>()

const reason = ref('')
const error = ref('')
const busy = ref(false)
const trimmed = computed(() => reason.value.trim())
const valid = computed(() => trimmed.value.length >= 1 && trimmed.value.length <= 500)

watch(open, (isOpen) => {
  if (isOpen) {
    reason.value = ''
    error.value = ''
  }
})

async function confirm() {
  if (!valid.value || busy.value) return
  busy.value = true
  error.value = ''
  try {
    await props.run(trimmed.value)
    open.value = false
    emit('done')
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AModal v-model:open="open" :title="title" :description="description" size="md">
    <form class="reason" @submit.prevent="confirm">
      <ATextarea
        v-model="reason"
        label="Reason (kept in the audit log)"
        :maxlength="500"
        show-count
        required
        data-test="reason"
      />
      <ABanner v-if="error" tone="danger" compact>{{ error }}</ABanner>
    </form>
    <template #footer>
      <AButton variant="ghost" @click="open = false">Cancel</AButton>
      <AButton
        :variant="danger ? 'danger-solid' : 'primary'"
        :disabled="!valid"
        :loading="busy"
        data-test="confirm"
        @click="confirm"
      >
        {{ confirmLabel }}
      </AButton>
    </template>
  </AModal>
</template>

<style scoped>
.reason {
  display: grid;
  gap: var(--space-3);
}
</style>
