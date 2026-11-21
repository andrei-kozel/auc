/**
 * Browser-local settings (M1 design §8.1): keyboard hotkeys in `auc.hotkeys`. Appearance stays
 * in the existing useTheme (`auc.theme`, `auc.palette`). Losing these on a browser reset is
 * acceptable.
 */
import { readonly, ref } from 'vue'

export const hotkeyActions = [
  'timerToggle',
  'timerReset',
  'timerPlus',
  'timerMinus',
  'timerDouble',
  'focusAddLot',
  'focusSearch',
  'focusQueue',
] as const
export type HotkeyAction = (typeof hotkeyActions)[number]
export type Hotkeys = Record<HotkeyAction, string>

export const defaultHotkeys: Hotkeys = {
  timerToggle: 'Alt+S',
  timerReset: 'Alt+R',
  timerPlus: 'Alt+=',
  timerMinus: 'Alt+-',
  timerDouble: 'Alt+D',
  focusAddLot: 'Alt+N',
  focusSearch: 'Alt+F',
  focusQueue: 'Alt+Q',
}

const STORAGE_KEY = 'auc.hotkeys'
const modifierOrder = ['Ctrl', 'Alt', 'Shift', 'Meta'] as const

/** Physical punctuation keys by `event.code` (on ЙЦУКЕН several of them type Cyrillic letters). */
const punctuation: Record<string, string> = {
  Equal: '=',
  NumpadAdd: '=',
  Minus: '-',
  NumpadSubtract: '-',
  BracketLeft: '[',
  BracketRight: ']',
  Semicolon: ';',
  Quote: "'",
  Comma: ',',
  Period: '.',
  Slash: '/',
  Backslash: '\\',
  Backquote: '`',
}

/**
 * The binding of a key press, e.g. "Alt+S", or undefined for a bare modifier. Letters, digits and
 * punctuation come from `event.code`, so a binding works whatever the keyboard layout (Russian
 * included).
 */
export function bindingOf(
  event: Pick<KeyboardEvent, 'key' | 'code' | 'ctrlKey' | 'altKey' | 'shiftKey' | 'metaKey'>,
): string | undefined {
  if (['Control', 'Alt', 'Shift', 'Meta', 'AltGraph'].includes(event.key)) return undefined
  let key: string
  if (/^Key[A-Z]$/.test(event.code)) key = event.code.slice(3)
  else if (/^Digit\d$/.test(event.code)) key = event.code.slice(5)
  else if (/^Numpad\d$/.test(event.code)) key = event.code.slice(6)
  else if (punctuation[event.code] !== undefined) key = punctuation[event.code]!
  else if (event.code === 'Space' || event.key === ' ') key = 'Space'
  else if (event.key.length === 1) key = event.key.toUpperCase()
  else key = event.key
  const mods = {
    Ctrl: event.ctrlKey,
    Alt: event.altKey,
    Shift: event.shiftKey,
    Meta: event.metaKey,
  }
  return [...modifierOrder.filter((m) => mods[m]), key].join('+')
}

const bindingPattern = /^(?:(?:Ctrl|Alt|Shift|Meta)\+)+[^+]+$/

/**
 * Bindings need at least one modifier and then one key ("Alt+S", "Ctrl+Shift+=") so they never
 * fire while someone types into the page. A bare "+" or anything else is refused.
 */
export function hasModifier(binding: string): boolean {
  return bindingPattern.test(binding)
}

/**
 * Stored bindings, validated: unknown or invalid values take the default, and a binding stored
 * for two actions (an edited or corrupted value) stays with the first; the other gets a default
 * nobody uses.
 */
function read(): Hotkeys {
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY)
    if (!raw) return { ...defaultHotkeys }
    const parsed = JSON.parse(raw) as Partial<Record<string, unknown>> | null
    const result = { ...defaultHotkeys }
    for (const action of hotkeyActions) {
      const value = parsed?.[action]
      if (typeof value === 'string' && hasModifier(value)) result[action] = value
    }
    const seen = new Set<string>()
    for (const action of hotkeyActions) {
      if (seen.has(result[action])) {
        const taken = new Set(Object.values(result))
        const free = [defaultHotkeys[action], ...Object.values(defaultHotkeys)].find(
          (binding) => !taken.has(binding),
        )
        if (free) result[action] = free
      }
      seen.add(result[action])
    }
    return result
  } catch {
    return { ...defaultHotkeys }
  }
}

const hotkeys = ref<Hotkeys>({ ...defaultHotkeys })
let loaded = false
let listening = false

function persist() {
  try {
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(hotkeys.value))
  } catch {
    /* storage blocked: lasts for this page */
  }
}

export function useLocalSettings() {
  if (!loaded && typeof window !== 'undefined') {
    hotkeys.value = read()
    loaded = true
    if (!listening) {
      // Another tab of this browser rebound a key: follow it.
      window.addEventListener('storage', (event) => {
        if (event.key === STORAGE_KEY || event.key === null) hotkeys.value = read()
      })
      listening = true
    }
  }

  /**
   * Rebinds an action. A binding another action used moves here, and that action takes this
   * one's previous binding (a swap). Returns the other action, if any.
   */
  function setHotkey(action: HotkeyAction, binding: string): HotkeyAction | undefined {
    const other = hotkeyActions.find((a) => a !== action && hotkeys.value[a] === binding)
    const next = { ...hotkeys.value, [action]: binding }
    if (other) next[other] = hotkeys.value[action]
    hotkeys.value = next
    persist()
    return other
  }

  function resetHotkeys() {
    hotkeys.value = { ...defaultHotkeys }
    persist()
  }

  return { hotkeys: readonly(hotkeys), setHotkey, resetHotkeys }
}

/** Test hook: forget the cached settings so the next use reads localStorage again. */
export function resetLocalSettingsCache() {
  loaded = false
  hotkeys.value = { ...defaultHotkeys }
}
