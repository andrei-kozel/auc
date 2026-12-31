import { inject, provide, type InjectionKey } from 'vue'
import { useLocalSettings, type HotkeyAction } from '@/features/settings/local'

const active: InjectionKey<boolean> = Symbol('board shortcuts')

/** The board listens to the shortcuts (useHotkeys): its controls may name them. */
export const provideShortcuts = () => provide(active, true)

/**
 * Shortcuts in hover titles (DT-21), as they are set in Settings: "Start (Alt+S)". A moderator's
 * board has none, and names none.
 */
export function useShortcuts() {
  const on = inject(active, false)
  const { hotkeys } = useLocalSettings()
  /** For a control whose text is visible: a title only when there is a shortcut to tell. */
  const shortcutTitle = (text: string, action: HotkeyAction) =>
    on ? `${text} (${hotkeys.value[action]})` : undefined
  /** For an icon button: its name, with the shortcut when there is one. */
  const iconTitle = (text: string, action: HotkeyAction) => shortcutTitle(text, action) ?? text
  return { shortcutTitle, iconTitle }
}
