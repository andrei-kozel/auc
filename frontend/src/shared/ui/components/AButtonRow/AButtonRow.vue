<script setup lang="ts">
/**
 * A row of buttons that never wraps by accident (UX-27). It does one of these:
 * - by default it stays on one line; put what does not fit into an `AMenu` ("⋯") at its end;
 * - with `stack` it is one line, or every button at full width under the other: `stack` alone for
 *   two buttons, `:stack="420"` for more (one line from that width of the row, in px).
 */
const props = withDefaults(
  defineProps<{
    stack?: boolean | number
    /** The buttons share the whole width; icon buttons and the "⋯" keep their size. */
    fill?: boolean
    /** `end` is for dialogs: the main button is the last in the line and the first in a stack. */
    align?: 'start' | 'end'
  }>(),
  { stack: false, align: 'start' },
)
</script>

<template>
  <div
    class="a-button-row"
    :class="[
      `a-button-row--${props.align}`,
      {
        'a-button-row--fill': props.fill,
        'a-button-row--pair': props.stack === true,
        'a-button-row--stack': typeof props.stack === 'number',
      },
    ]"
    :style="
      typeof props.stack === 'number' ? { '--a-button-row-line': `${props.stack}px` } : undefined
    "
  >
    <div class="a-button-row__items"><slot /></div>
  </div>
</template>

<style scoped>
.a-button-row {
  flex: 1 1 100%;
  min-width: 0;
  container-type: inline-size;
}

.a-button-row__items {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.a-button-row--end > .a-button-row__items {
  justify-content: flex-end;
}

.a-button-row--fill > .a-button-row__items > :deep(:not(.a-icon-button, .a-menu)) {
  flex: 1 1 auto;
}

/* A button that opens a popover sits in the popover's own box. */
.a-button-row--fill > .a-button-row__items > :deep(.a-popover > .a-button) {
  flex: 1 1 auto;
}

/* Two buttons: side by side, or (when they do not fit) one full row each. */
.a-button-row--pair > .a-button-row__items {
  flex-wrap: wrap;
}

@container (max-width: 479px) {
  .a-button-row--pair > .a-button-row__items > :deep(*) {
    flex: 1 1 auto;
  }
}

/* More buttons: the width they are given is either nothing (then they keep their own) or far more
   than the row has (then each fills a row). There is no state in between. */
.a-button-row--stack > .a-button-row__items {
  flex-wrap: wrap;
}

.a-button-row--stack > .a-button-row__items > :deep(*) {
  flex: 0 1 calc((var(--a-button-row-line) - 100%) * 999);
}

/* In a stack the main button, last in the line, comes on top. */
.a-button-row--end:is(.a-button-row--pair, .a-button-row--stack) > .a-button-row__items {
  flex-wrap: wrap-reverse;
}
</style>
