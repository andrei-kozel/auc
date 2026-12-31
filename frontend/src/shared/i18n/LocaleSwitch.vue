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
  <div class="locale-switch" :class="{ 'locale-switch--latin': locale !== 'ru' }">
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

/* The browser measures every option, "Русский" included: on a page in another language that
   alone would download the Cyrillic font, so the option uses the system's. */
.locale-switch--latin {
  font-family: var(--font-sans-latin);
}
</style>
