<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import ASelect from '@/shared/ui/components/ASelect/ASelect.vue'
import { useLocale, type Locale } from './index'

const { t } = useI18n()
const { locale, locales, localeNames } = useLocale()

const options = computed(() => locales.map((value) => ({ value, label: localeNames[value] })))

function onChange(value: Locale | undefined) {
  if (value) locale.value = value
}
</script>

<template>
  <div class="locale-switch">
    <ASelect
      :model-value="locale"
      :options="options"
      :label="t('locale.label')"
      hide-label
      size="sm"
      @update:model-value="onChange"
    />
  </div>
</template>

<style scoped>
.locale-switch {
  width: fit-content;
}
</style>
