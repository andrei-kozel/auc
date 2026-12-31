<script setup lang="ts">
import type { IconName } from '../../icons/icons'
import AIcon from '../AIcon/AIcon.vue'

export type IconButtonVariant = 'secondary' | 'ghost' | 'subtle' | 'primary' | 'inverse'
export type IconButtonSize = 'sm' | 'md' | 'lg' | 'xl'

const props = withDefaults(
  defineProps<{
    icon: IconName
    /** Accessible name and hover title (a `title` attribute replaces the title); required because
        the button has no visible text. */
    label: string
    variant?: IconButtonVariant
    size?: IconButtonSize
    type?: 'button' | 'submit' | 'reset'
    disabled?: boolean
    /**
     * Inactive but still focusable (aria-disabled): use while the button's own command is in
     * flight, so keyboard focus is not lost (a disabled button drops focus to <body>).
     */
    softDisabled?: boolean
    /** Toggle state; renders aria-pressed when set. */
    pressed?: boolean
  }>(),
  { variant: 'secondary', size: 'lg', type: 'button', pressed: undefined },
)

const emit = defineEmits<{ click: [event: MouseEvent] }>()

const iconSizes: Record<IconButtonSize, number> = { sm: 14, md: 16, lg: 18, xl: 20 }

function onClick(event: MouseEvent) {
  if (props.disabled || props.softDisabled) {
    // A soft-disabled type="submit" button must not submit its form either.
    event.preventDefault()
    event.stopImmediatePropagation()
    return
  }
  emit('click', event)
}
</script>

<template>
  <button
    class="a-icon-button"
    :class="[`a-icon-button--${variant}`, `a-icon-button--${size}`]"
    :type="type"
    :disabled="disabled || undefined"
    :aria-disabled="softDisabled ? 'true' : undefined"
    :aria-label="label"
    :title="label"
    :aria-pressed="pressed"
    @click="onClick"
  >
    <AIcon :name="icon" :size="iconSizes[size]" />
  </button>
</template>

<style scoped>
.a-icon-button {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  width: var(--control-height-md);
  height: var(--control-height-md);
  padding: 0;
  border: var(--border-width) solid transparent;
  border-radius: var(--radius-control);
  color: var(--color-text);
  background: transparent;
  transition:
    background-color var(--duration-fast) var(--ease-standard),
    color var(--duration-fast) var(--ease-standard);
}

.a-icon-button--sm {
  border-radius: var(--radius-sm);
  width: var(--control-height-sm);
  height: var(--control-height-sm);
}

.a-icon-button--md {
  width: var(--space-10);
  height: var(--space-10);
}

/* Touch screens: the small and 40 px sizes grow to a full-size target. */
@media (pointer: coarse) {
  .a-icon-button--sm,
  .a-icon-button--md {
    width: var(--touch-target-min);
    height: var(--touch-target-min);
  }
}

.a-icon-button--xl {
  width: var(--control-height-lg);
  height: var(--control-height-lg);
}

.a-icon-button--secondary {
  background: var(--color-surface);
  border-color: var(--color-border);
}

.a-icon-button--secondary:hover:not(:disabled) {
  background: var(--color-surface-2);
}

.a-icon-button--ghost:hover:not(:disabled) {
  background: var(--color-surface-2);
}

.a-icon-button--subtle {
  background: var(--color-surface-2);
}

.a-icon-button--subtle:hover:not(:disabled) {
  background: var(--color-surface-3);
}

.a-icon-button--primary {
  background: var(--color-accent);
  color: var(--color-on-accent);
}

.a-icon-button--inverse {
  background: var(--color-inverse-bg);
  color: var(--color-inverse-fg);
}

.a-icon-button[aria-pressed='true'] {
  background: var(--color-accent-soft);
  color: var(--color-accent-fg);
}

.a-icon-button:disabled,
.a-icon-button[aria-disabled='true'] {
  background: var(--color-surface-2);
  border-color: var(--color-border);
  border-style: dashed;
  color: var(--color-text-3);
}
</style>
