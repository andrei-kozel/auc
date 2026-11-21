<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'

withDefaults(
  defineProps<{
    /** Accessible name of the popover panel. */
    label: string
    placement?: 'bottom-start' | 'bottom-end' | 'top-start' | 'top-end'
    /** Panel width in px. */
    width?: number
  }>(),
  { placement: 'bottom-start', width: 270 },
)

const open = defineModel<boolean>('open', { default: false })
const uid = useId()
const panelId = `a-popover-${uid}`
const root = ref<HTMLElement>()
const panel = ref<HTMLElement>()

const triggerProps = computed(() => ({
  'aria-expanded': (open.value ? 'true' : 'false') as 'true' | 'false',
  'aria-controls': panelId,
  'aria-haspopup': 'dialog' as const,
}))

function toggle() {
  open.value = !open.value
}

function close(restoreFocus = true) {
  if (!open.value) return
  open.value = false
  if (restoreFocus) {
    const trigger = root.value?.querySelector<HTMLElement>(`[aria-controls="${panelId}"]`)
    trigger?.focus()
  }
}

function onDocumentPointer(event: PointerEvent) {
  if (root.value && !root.value.contains(event.target as Node)) close(false)
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && open.value) {
    event.stopPropagation()
    close()
  }
}

watch(open, async (isOpen) => {
  if (typeof document === 'undefined') return
  if (isOpen) {
    document.addEventListener('pointerdown', onDocumentPointer, true)
    await nextTick()
    panel.value?.focus()
  } else {
    document.removeEventListener('pointerdown', onDocumentPointer, true)
  }
})

onBeforeUnmount(() => document.removeEventListener('pointerdown', onDocumentPointer, true))
</script>

<template>
  <span ref="root" class="a-popover" @keydown="onKeydown">
    <slot name="trigger" :toggle="toggle" :open="open" :trigger-props="triggerProps" />
    <Transition name="a-popover">
      <div
        v-if="open"
        :id="panelId"
        ref="panel"
        class="a-popover__panel"
        :class="`a-popover__panel--${placement}`"
        :style="{ width: `${width}px` }"
        role="dialog"
        :aria-label="label"
        tabindex="-1"
      >
        <slot :close="close" />
      </div>
    </Transition>
  </span>
</template>

<style scoped>
.a-popover {
  position: relative;
  display: inline-flex;
}

.a-popover__panel {
  position: absolute;
  z-index: var(--z-popover);
  max-width: calc(100vw - 2 * var(--layout-gutter));
  padding: var(--space-3);
  border: var(--border-width) solid var(--color-border);
  border-radius: var(--radius-inner);
  background: var(--color-surface);
  color: var(--color-text);
  box-shadow: var(--shadow-2);
}

.a-popover__panel:focus {
  outline: none;
}

.a-popover__panel--bottom-start {
  top: calc(100% + var(--space-2));
  left: 0;
}

.a-popover__panel--bottom-end {
  top: calc(100% + var(--space-2));
  right: 0;
}

.a-popover__panel--top-start {
  bottom: calc(100% + var(--space-2));
  left: 0;
}

.a-popover__panel--top-end {
  bottom: calc(100% + var(--space-2));
  right: 0;
}

.a-popover-enter-active,
.a-popover-leave-active {
  transition:
    opacity var(--duration-fast) var(--ease-out),
    transform var(--duration-fast) var(--ease-out);
}

.a-popover-enter-from,
.a-popover-leave-to {
  opacity: 0;
  transform: translateY(-4px);
}
</style>
