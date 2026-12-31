<script setup lang="ts">
import { computed } from 'vue'
import type { LotType } from '../../tokens'
import AIcon from '../AIcon/AIcon.vue'

const props = withDefaults(
  defineProps<{
    /** Lot type; sets the dot to the fixed type colour. */
    type?: LotType
    /** Any CSS colour for the dot, when not a lot type. */
    dotColor?: string
    /** Makes the chip a toggle button (filters). Leave undefined for a static chip. */
    pressed?: boolean
    /** Shows a remove button with this accessible name. */
    removeLabel?: string
    disabled?: boolean
    numeric?: boolean
  }>(),
  { type: undefined, dotColor: undefined, pressed: undefined, removeLabel: undefined },
)

const emit = defineEmits<{ toggle: [pressed: boolean]; remove: [] }>()

const dot = computed(() =>
  props.type ? `var(--color-type-${props.type})` : (props.dotColor ?? undefined),
)
const interactive = computed(() => props.pressed !== undefined)
</script>

<template>
  <span
    class="a-chip"
    :class="{
      'a-chip--pressed': pressed,
      'a-chip--interactive': interactive || removeLabel,
      'a-num': numeric,
    }"
  >
    <component
      :is="interactive ? 'button' : 'span'"
      class="a-chip__body"
      :type="interactive ? 'button' : undefined"
      :aria-pressed="interactive ? pressed : undefined"
      :disabled="interactive ? disabled : undefined"
      @click="interactive && emit('toggle', !pressed)"
    >
      <span v-if="dot" class="a-chip__dot" :style="{ background: dot }" aria-hidden="true" />
      <span class="a-chip__text"><slot /></span>
    </component>
    <button
      v-if="removeLabel"
      type="button"
      class="a-chip__remove"
      :aria-label="removeLabel"
      :disabled="disabled"
      @click="emit('remove')"
    >
      <AIcon name="x" :size="12" />
    </button>
  </span>
</template>

<style scoped>
/* A label longer than the room (a custom type has up to 40 characters) ends in an ellipsis. */
.a-chip {
  display: inline-flex;
  align-items: center;
  max-width: 100%;
  height: 28px;
  border-radius: var(--radius-pill);
  background: var(--color-surface);
  border: var(--border-width) solid var(--color-border);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  white-space: nowrap;
}

.a-chip__body {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1-5);
  min-width: 0;
  height: 100%;
  padding: 0 var(--space-3);
  border: 0;
  border-radius: inherit;
  background: transparent;
  color: inherit;
  font: inherit;
}

.a-chip__body:has(+ .a-chip__remove) {
  padding-right: var(--space-1);
}

.a-chip__text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}

.a-chip__dot {
  flex: none;
  width: 8px;
  height: 8px;
  border-radius: var(--radius-pill);
}

.a-chip--pressed {
  background: var(--color-accent-soft);
  border-color: var(--color-accent);
  color: var(--color-accent-fg);
}

.a-chip__remove {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  margin-right: 3px;
  padding: 0;
  border: 0;
  border-radius: var(--radius-pill);
  background: transparent;
  color: var(--color-text-2);
}

/*
 * Touch screens: filter chips and remove buttons are full-size targets; static chips stay 28 px.
 * The buttons reach over the chip's border so the whole chip is the target.
 */
@media (pointer: coarse) {
  .a-chip--interactive {
    height: var(--touch-target-min);
  }

  .a-chip--interactive .a-chip__body,
  .a-chip__remove {
    height: calc(100% + 2 * var(--border-width));
    margin-block: calc(-1 * var(--border-width));
  }

  .a-chip__remove {
    width: var(--touch-target-min);
    margin-right: calc(-1 * var(--border-width));
  }
}

.a-chip__remove:hover {
  background: var(--color-surface-3);
  color: var(--color-text);
}
</style>
