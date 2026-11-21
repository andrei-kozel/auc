<script setup lang="ts">
import { nextTick, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton } from '@/shared/ui'
import {
  bindingOf,
  hasModifier,
  hotkeyActions,
  useLocalSettings,
  type HotkeyAction,
} from '../local'

/** Hotkeys (M1-11): rebind each board action; stored in this browser. */
const { t } = useI18n()
const { hotkeys, setHotkey, resetHotkeys } = useLocalSettings()

const recording = ref<HotkeyAction | null>(null)
const message = ref('')
const recorders = ref<Record<string, HTMLButtonElement | null>>({})

async function record(action: HotkeyAction) {
  recording.value = action
  message.value = ''
  await nextTick()
  recorders.value[action]?.focus()
}

function onKeydown(action: HotkeyAction, event: KeyboardEvent) {
  if (recording.value !== action) return
  if (event.key === 'Tab') {
    recording.value = null
    return
  }
  event.preventDefault()
  event.stopPropagation()
  if (event.key === 'Escape') {
    recording.value = null
    return
  }
  const binding = bindingOf(event)
  if (!binding) return
  if (!hasModifier(binding)) {
    message.value = t('hotkeys.needModifier')
    return
  }
  const previous = hotkeys.value[action]
  const moved = setHotkey(action, binding)
  message.value = moved
    ? t('hotkeys.moved', { binding, action: t(`hotkeys.actions.${moved}`), other: previous })
    : ''
  recording.value = null
}

function reset() {
  resetHotkeys()
  recording.value = null
  message.value = ''
}
</script>

<template>
  <p class="hotkeys__lead">{{ t('hotkeys.lead') }}</p>
  <ul class="hotkeys">
    <li v-for="action in hotkeyActions" :key="action" class="hotkeys__row" data-test="hotkey-row">
      <span class="hotkeys__action">{{ t(`hotkeys.actions.${action}`) }}</span>
      <kbd class="hotkeys__kbd a-num" data-test="hotkey-binding">{{ hotkeys[action] }}</kbd>
      <button
        :ref="(el) => (recorders[action] = el as HTMLButtonElement | null)"
        type="button"
        class="hotkeys__change"
        :class="{ 'hotkeys__change--recording': recording === action }"
        :aria-label="t('hotkeys.changeLabel', { action: t(`hotkeys.actions.${action}`) })"
        data-test="hotkey-change"
        @click="record(action)"
        @keydown="onKeydown(action, $event)"
        @blur="recording === action && (recording = null)"
      >
        {{ recording === action ? t('hotkeys.recording') : t('hotkeys.change') }}
      </button>
    </li>
  </ul>
  <p class="hotkeys__message" aria-live="polite" data-test="hotkey-message">{{ message }}</p>
  <div>
    <AButton variant="ghost" size="sm" icon-start="reset" @click="reset">{{
      t('hotkeys.reset')
    }}</AButton>
  </div>
</template>

<style scoped>
.hotkeys__lead,
.hotkeys__message {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.hotkeys {
  display: flex;
  flex-direction: column;
  margin: var(--space-2) 0 0;
  padding: 0;
  list-style: none;
}

.hotkeys__row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-2-5) 0;
  border-top: 1px solid var(--color-border);
}

.hotkeys__action {
  flex: 1 1 240px;
}

.hotkeys__kbd {
  min-width: 72px;
  padding: var(--space-1) var(--space-2);
  border: 1px solid var(--color-border-strong);
  border-radius: var(--radius-xs);
  background: var(--color-surface-2);
  font-family: var(--font-sans);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  text-align: center;
}

.hotkeys__change {
  min-height: var(--control-height-sm);
  padding: 0 var(--space-3);
  border: 1px solid var(--color-border-strong);
  border-radius: var(--radius-pill);
  background: transparent;
  color: var(--color-text);
  font-weight: var(--font-weight-semibold);
  cursor: pointer;
}

.hotkeys__change--recording {
  border-color: var(--color-accent);
  background: var(--color-accent-soft);
  color: var(--color-accent-fg);
}
</style>
