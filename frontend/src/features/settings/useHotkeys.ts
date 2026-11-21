import { onBeforeUnmount, onMounted } from 'vue'
import { bindingOf, hotkeyActions, useLocalSettings, type HotkeyAction } from './local'

function isTyping(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  if (target.isContentEditable) return true
  const tag = target.tagName
  if (tag === 'TEXTAREA' || tag === 'SELECT') return true
  if (tag !== 'INPUT') return false
  const type = (target as HTMLInputElement).type
  return !['checkbox', 'radio', 'button', 'submit', 'range', 'color', 'file'].includes(type)
}

/**
 * Board hotkeys (M1-11): runs the handler bound to a key press, ignored while typing in a field
 * or while a dialog is open.
 */
export function useHotkeys(handlers: Partial<Record<HotkeyAction, () => void>>) {
  const { hotkeys } = useLocalSettings()

  function onKeydown(event: KeyboardEvent) {
    if (event.defaultPrevented || event.repeat || isTyping(event.target)) return
    if (document.querySelector('[role="dialog"][aria-modal="true"]')) return
    const binding = bindingOf(event)
    if (!binding) return
    const action = hotkeyActions.find((a) => hotkeys.value[a] === binding)
    const handler = action ? handlers[action] : undefined
    if (!handler) return
    event.preventDefault()
    handler()
  }

  onMounted(() => window.addEventListener('keydown', onKeydown))
  onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown))
}
