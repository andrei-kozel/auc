<script setup lang="ts">
import { computed, ref, toRaw, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AModal, useToast } from '@/shared/ui'
import type { WheelSettings } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { commandErrorMessage } from '@/features/auction/commandErrors'
import { SettingsConflictError, useSettingsStore } from '@/features/settings/store'
import WheelSection from '@/features/settings/components/WheelSection.vue'

/**
 * Spin settings opened from the wheel page (design "3 · Wheel", settings sheet): the same
 * fields as Settings → Wheel, saved to the account settings. A spin already drawn keeps the
 * settings it was drawn with.
 */
const open = defineModel<boolean>('open', { default: false })
defineProps<{
  /** The wheel turns or a game is on: its format stays. */
  formatLocked?: boolean
}>()

const { t } = useI18n()
const fmt = useFormat()
const toast = useToast()
const store = useSettingsStore()

const clone = (value: WheelSettings) => structuredClone(toRaw(value)) as WheelSettings
const draft = ref<WheelSettings>(clone(store.settings.wheel))
const valid = ref(true)
const changed = computed(() => JSON.stringify(draft.value) !== JSON.stringify(store.settings.wheel))

watch(open, (isOpen) => {
  if (!isOpen) return
  draft.value = clone(store.settings.wheel)
  valid.value = true
})

async function save() {
  if (!valid.value || store.saving) return
  if (!changed.value) {
    open.value = false
    return
  }
  const wheel = clone(draft.value)
  try {
    await store.update((settings) => {
      settings.wheel = wheel
    })
    open.value = false
    toast.show({ message: t('settings.saved'), tone: 'success' })
  } catch (error) {
    if (error instanceof SettingsConflictError) {
      draft.value = clone(store.settings.wheel)
      toast.show({ message: t('settings.conflict'), tone: 'danger', duration: 10000 })
    } else {
      toast.show({ message: commandErrorMessage(error, t, undefined, fmt.num), tone: 'danger' })
    }
  }
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('wheel.settingsTitle')"
    :description="t('wheel.settingsDescription')"
    :close-label="t('wheel.close')"
    icon="sliders"
    :persistent="store.saving"
  >
    <form id="wheel-settings-form" data-test="wheel-settings-form" @submit.prevent="save">
      <WheelSection v-model="draft" :format-locked="formatLocked" @valid="(ok) => (valid = ok)" />
    </form>
    <template #footer="{ close }">
      <AButton variant="secondary" :disabled="store.saving" @click="close">
        {{ t('settings.discard') }}
      </AButton>
      <AButton
        type="submit"
        form="wheel-settings-form"
        :soft-disabled="!valid"
        :loading="store.saving"
        data-test="wheel-settings-save"
      >
        {{ t('wheel.settingsSave') }}
      </AButton>
    </template>
  </AModal>
</template>
