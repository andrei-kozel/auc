/**
 * How the wheel is played next: format, lots per duel and how many lots to spin for. Used at
 * once and remembered in the settings after a pause, so holding a stepper is one save.
 */
import { onBeforeUnmount, shallowRef, watch } from 'vue'
import type { WheelFormat, WheelSettings } from '@/shared/api/contract'
import { SettingsConflictError, useSettingsStore } from '@/features/settings/store'

export interface WheelOptions {
  format: WheelFormat
  group: number
  show: number
}

export const saveOptionsDelay = { ms: 600 }

const optionsOf = (wheel: WheelSettings): WheelOptions => ({
  format: wheel.format || 'normal',
  group: wheel.group || 2,
  show: wheel.show || 10,
})

export function useWheelOptions(onSaveFailed: () => void) {
  const settings = useSettingsStore()
  const options = shallowRef<WheelOptions>(optionsOf(settings.settings.wheel))
  let timer: ReturnType<typeof setTimeout> | undefined
  /** Changes not saved yet: settings arriving meanwhile must not undo them. */
  let unsaved = false

  watch(
    () => settings.settings.wheel,
    (wheel) => {
      if (!unsaved) options.value = optionsOf(wheel)
    },
  )

  async function save() {
    clearTimeout(timer)
    timer = undefined
    if (!unsaved) return
    const wanted = options.value
    const put = () => settings.update((draft) => Object.assign(draft.wheel, wanted))
    try {
      // Another tab saved first: the newer settings are here now, change those.
      await put().catch((error: unknown) => {
        if (error instanceof SettingsConflictError) return put()
        throw error
      })
    } catch {
      onSaveFailed()
    }
    if (options.value === wanted) unsaved = false
  }

  function change(patch: Partial<WheelOptions>) {
    options.value = { ...options.value, ...patch }
    // Without the stored settings there is nothing to save onto: the choice holds for this page.
    unsaved = true
    if (settings.status !== 'ready') return
    clearTimeout(timer)
    timer = setTimeout(() => void save(), saveOptionsDelay.ms)
  }

  onBeforeUnmount(() => {
    if (timer) void save()
  })

  return { options, change, save }
}
