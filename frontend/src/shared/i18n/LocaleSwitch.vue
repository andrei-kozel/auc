<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import ASelect from '@/shared/ui/components/ASelect/ASelect.vue'
import { useLocale, type Locale } from './index'

/** `compact`: on a narrow phone the closed list shows only the language's code. */
defineProps<{ compact?: boolean }>()

const { t } = useI18n()
const { locale, locales, localeNames } = useLocale()

const options = computed(() => locales.map((value) => ({ value, label: localeNames[value] })))

function onChange(value: Locale | undefined) {
  if (value) locale.value = value
}
</script>

<template>
  <div
    class="locale-switch"
    :class="{ 'locale-switch--latin': locale !== 'ru', 'locale-switch--compact': compact }"
    :data-code="locale"
  >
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

@media (max-width: 400px) {
  .locale-switch--compact {
    position: relative;
    width: var(--control-height-md);
  }

  .locale-switch--compact::before {
    content: attr(data-code);
    position: absolute;
    inset: 0;
    z-index: var(--z-raised);
    display: grid;
    place-items: center;
    font-weight: var(--font-weight-semibold);
    text-transform: uppercase;
    pointer-events: none;
  }

  .locale-switch--compact :deep(select) {
    padding: 0;
    color: transparent;
  }

  .locale-switch--compact :deep(svg) {
    display: none;
  }
}
</style>
