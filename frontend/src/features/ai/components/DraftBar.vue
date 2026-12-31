<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { ABanner, AButton, AButtonRow } from '@/shared/ui'

/** The save bar of a draft with a version: unsaved edits, and the choice after a conflict. */
defineProps<{
  dirty: boolean
  saving: boolean
  remoteChanged: boolean
  saveLabel: string
}>()
const emit = defineEmits<{ save: []; discard: []; useTheirs: []; keepMine: [] }>()
const { t } = useI18n()
</script>

<template>
  <ABanner v-if="remoteChanged" tone="warning" compact data-test="draft-remote">
    {{ t('settings.remoteChanged') }}
    <template #actions>
      <AButton variant="secondary" size="sm" data-test="draft-theirs" @click="emit('useTheirs')">{{
        t('settings.useTheirs')
      }}</AButton>
      <AButton variant="ghost" size="sm" data-test="draft-mine" @click="emit('keepMine')">{{
        t('settings.keepMine')
      }}</AButton>
    </template>
  </ABanner>
  <div v-else-if="dirty" class="draft-bar" role="region" :aria-label="t('settings.unsaved')">
    <p>{{ t('settings.unsaved') }}</p>
    <AButtonRow stack align="end" class="draft-bar__buttons">
      <AButton
        variant="ghost"
        :disabled="saving"
        data-test="draft-discard"
        @click="emit('discard')"
        >{{ t('settings.discard') }}</AButton
      >
      <AButton :loading="saving" data-test="draft-save" @click="emit('save')">{{
        saveLabel
      }}</AButton>
    </AButtonRow>
  </div>
</template>

<style scoped>
.draft-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-2) var(--space-3);
  padding: var(--space-3) var(--space-4);
  border: var(--border-width) solid var(--color-accent);
  border-radius: var(--radius-banner);
}

.draft-bar p {
  flex: 1 1 auto;
}

/* Next to the text where both fit; else a line of its own. */
.draft-bar__buttons {
  flex: 1 1 280px;
}
</style>
