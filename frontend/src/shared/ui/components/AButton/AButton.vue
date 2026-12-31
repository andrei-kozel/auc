<script setup lang="ts">
import { computed } from 'vue'
import type { IconName } from '../../icons/icons'
import AIcon from '../AIcon/AIcon.vue'
import ASpinner from '../ASpinner/ASpinner.vue'

export type ButtonVariant = 'primary' | 'secondary' | 'ghost' | 'danger' | 'danger-solid'
export type ButtonSize = 'sm' | 'md' | 'lg'

const props = withDefaults(
  defineProps<{
    /**
     * `ghost` is a plain button in the text colour: an accent can be a red that reads as danger
     * (Caesar). `danger` always has an icon, so that colour is not the only sign.
     */
    variant?: ButtonVariant
    size?: ButtonSize
    type?: 'button' | 'submit' | 'reset'
    disabled?: boolean
    /**
     * Disabled but still focusable (aria-disabled), so a tooltip can explain why.
     * Use this for permission-denied actions.
     */
    softDisabled?: boolean
    loading?: boolean
    iconStart?: IconName
    iconEnd?: IconName
    block?: boolean
    /** In a row that is too narrow the label ends in "…"; give the full text as `title`. */
    truncate?: boolean
    /** Renders an <a> instead of a <button>. */
    href?: string
  }>(),
  {
    variant: 'primary',
    size: 'md',
    type: 'button',
    iconStart: undefined,
    iconEnd: undefined,
    href: undefined,
  },
)

const emit = defineEmits<{ click: [event: MouseEvent] }>()

const inactive = computed(() => props.disabled || props.softDisabled || props.loading)
const iconSize = computed(() => (props.size === 'sm' ? 14 : 16))

function onClick(event: MouseEvent) {
  if (inactive.value) {
    event.preventDefault()
    event.stopImmediatePropagation()
    return
  }
  emit('click', event)
}
</script>

<template>
  <component
    :is="href ? 'a' : 'button'"
    :href="href && !inactive ? href : undefined"
    :type="href ? undefined : type"
    :disabled="href ? undefined : disabled || undefined"
    :aria-disabled="softDisabled || (href && disabled) ? 'true' : undefined"
    :aria-busy="loading ? 'true' : undefined"
    class="a-button"
    :class="[
      `a-button--${variant}`,
      `a-button--${size}`,
      {
        'a-button--block': block,
        'a-button--truncate': truncate,
        'a-button--inactive': disabled || softDisabled,
        'a-button--loading': loading,
      },
    ]"
    @click="onClick"
  >
    <ASpinner v-if="loading" class="a-button__spinner" :size="iconSize" />
    <span class="a-button__content">
      <slot name="icon-start"><AIcon v-if="iconStart" :name="iconStart" :size="iconSize" /></slot>
      <span v-if="truncate" class="a-button__label"><slot /></span>
      <slot v-else />
      <slot name="icon-end"><AIcon v-if="iconEnd" :name="iconEnd" :size="iconSize" /></slot>
    </span>
  </component>
</template>

<style scoped>
.a-button {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  height: var(--control-height-md);
  padding: 0 var(--space-4);
  border: var(--border-width) solid transparent;
  border-radius: var(--radius-control);
  font-family: var(--font-sans);
  font-size: var(--font-size-base);
  font-weight: var(--font-weight-medium);
  line-height: 1;
  text-decoration: none;
  white-space: nowrap;
  cursor: pointer;
  transition:
    background-color var(--duration-fast) var(--ease-standard),
    border-color var(--duration-fast) var(--ease-standard),
    color var(--duration-fast) var(--ease-standard),
    filter var(--duration-fast) var(--ease-standard);
}

.a-button__content {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1-5);
}

.a-button--sm {
  height: var(--control-height-sm);
  border-radius: var(--radius-sm);
  padding: 0 var(--space-3);
  font-size: var(--font-size-sm);
}

/* Touch screens: small buttons are full-size targets; desktop keeps the compact size. */
@media (pointer: coarse) {
  .a-button--sm {
    height: var(--touch-target-min);
    min-width: var(--touch-target-min);
  }
}

.a-button--lg {
  height: var(--control-height-lg);
  padding: 0 var(--space-6);
  font-size: var(--font-size-lg);
}

.a-button--block {
  display: flex;
  width: 100%;
}

.a-button--truncate {
  flex: 0 1 auto;
  min-width: 0;
}

.a-button--truncate .a-button__content {
  min-width: 0;
}

.a-button__label {
  overflow: hidden;
  line-height: var(--line-height-body);
  text-overflow: ellipsis;
}

.a-button--primary {
  background: var(--color-accent);
  color: var(--color-on-accent);
}

.a-button--primary:hover:not(.a-button--inactive, .a-button--loading) {
  filter: brightness(1.08);
}

.a-button--secondary {
  background: var(--color-surface);
  border-color: var(--color-border);
  color: var(--color-text);
  font-weight: var(--font-weight-medium);
}

.a-button--secondary:hover:not(.a-button--inactive, .a-button--loading) {
  background: var(--color-surface-2);
}

.a-button--ghost {
  background: transparent;
  color: var(--color-text);
}

.a-button--ghost:hover:not(.a-button--inactive, .a-button--loading) {
  background: var(--color-surface-3);
}

.a-button--danger {
  background: transparent;
  border-color: var(--color-danger);
  color: var(--color-danger);
  font-weight: var(--font-weight-medium);
}

.a-button--danger:hover:not(.a-button--inactive, .a-button--loading) {
  background: var(--color-danger-soft);
}

.a-button--danger-solid {
  background: var(--color-danger);
  color: var(--color-on-danger);
}

.a-button--danger-solid:hover:not(.a-button--inactive, .a-button--loading) {
  filter: brightness(1.08);
}

/* Disabled as drawn on the design-system board: dashed border, sunken fill, subtle text. */
.a-button--inactive {
  background: var(--color-surface-2);
  border: var(--border-width) dashed var(--color-border-strong);
  color: var(--color-text-3);
  cursor: not-allowed;
  filter: none;
}

.a-button--loading {
  cursor: progress;
}

.a-button--loading .a-button__content {
  visibility: hidden;
}

.a-button__spinner {
  position: absolute;
}
</style>
