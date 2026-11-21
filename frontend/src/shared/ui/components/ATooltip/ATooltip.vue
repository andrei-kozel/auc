<script setup lang="ts">
import { onBeforeUnmount, ref, useId } from 'vue'

const props = withDefaults(
  defineProps<{
    /** Tooltip text; or use the "content" slot for rich text. */
    text?: string
    placement?: 'bottom' | 'top'
    /** ms before showing on hover; focus shows immediately. */
    delay?: number
    /** Force visible (style guide, onboarding). */
    open?: boolean
    width?: number
  }>(),
  { text: undefined, placement: 'bottom', delay: 300, open: undefined, width: 240 },
)

const tooltipId = `a-tooltip-${useId()}`
const visible = ref(false)
let timer: ReturnType<typeof setTimeout> | undefined

function show(immediate = false) {
  clearTimeout(timer)
  if (immediate || props.delay <= 0) visible.value = true
  else timer = setTimeout(() => (visible.value = true), props.delay)
}

function hide() {
  clearTimeout(timer)
  visible.value = false
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && visible.value) {
    event.stopPropagation()
    hide()
  }
}

onBeforeUnmount(() => clearTimeout(timer))
</script>

<template>
  <span
    class="a-tooltip"
    @mouseenter="show()"
    @mouseleave="hide"
    @focusin="show(true)"
    @focusout="hide"
    @keydown="onKeydown"
  >
    <!-- Bind describedBy to the trigger: <AButton :aria-describedby="describedBy"> -->
    <slot :described-by="tooltipId" />
    <span
      v-show="open ?? visible"
      :id="tooltipId"
      role="tooltip"
      class="a-tooltip__bubble"
      :class="`a-tooltip__bubble--${placement}`"
      :style="{ width: `${width}px` }"
    >
      <slot name="content">{{ text }}</slot>
    </span>
  </span>
</template>

<style scoped>
.a-tooltip {
  position: relative;
  display: inline-flex;
}

.a-tooltip__bubble {
  position: absolute;
  left: 0;
  z-index: var(--z-tooltip);
  max-width: calc(100vw - 2 * var(--layout-gutter));
  padding: var(--space-2) var(--space-2-5);
  border-radius: var(--radius-sm);
  background: var(--color-inverse-bg);
  color: var(--color-inverse-fg);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  line-height: var(--line-height-body);
  pointer-events: none;
}

.a-tooltip__bubble--bottom {
  top: calc(100% + var(--space-2));
}

.a-tooltip__bubble--top {
  bottom: calc(100% + var(--space-2));
}
</style>
