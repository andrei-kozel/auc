<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ASegmented, useTheme, type Palette, type ThemePreference } from '@/shared/ui'
import LocaleSwitch from '@/shared/i18n/LocaleSwitch.vue'
import SettingRow from './SettingRow.vue'

/** Appearance (design 7, M1-11): mode, accent palette and language; local to this browser. */
const { t } = useI18n()
const theme = useTheme()

const modes = computed(() => [
  { value: 'dark' as ThemePreference, label: t('appearance.dark') },
  { value: 'light' as ThemePreference, label: t('appearance.light') },
  { value: 'system' as ThemePreference, label: t('appearance.system') },
])
const palettes = computed(() => [
  { value: 'sage' as Palette, label: t('appearance.sage') },
  { value: 'caesar' as Palette, label: t('appearance.caesar') },
  { value: 'stratos' as Palette, label: t('appearance.stratos') },
])
</script>

<template>
  <p class="appearance__local">{{ t('appearance.local') }}</p>
  <SettingRow :title="t('appearance.mode')" :description="t('appearance.modeHint')">
    <ASegmented
      :model-value="theme.preference.value"
      :options="modes"
      :label="t('appearance.mode')"
      size="sm"
      :stack="290"
      data-test="appearance-mode"
      @update:model-value="(v) => v && theme.setPreference(v)"
    />
  </SettingRow>
  <SettingRow :title="t('appearance.palette')">
    <ASegmented
      :model-value="theme.palette.value"
      :options="palettes"
      :label="t('appearance.palette')"
      size="sm"
      data-test="appearance-palette"
      @update:model-value="(v) => v && theme.setPalette(v)"
    />
  </SettingRow>
  <SettingRow :title="t('appearance.language')">
    <LocaleSwitch />
  </SettingRow>
</template>

<style scoped>
.appearance__local {
  padding-bottom: var(--space-2);
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}
</style>
