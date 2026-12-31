<script lang="ts">
import type { IconName } from '../../icons/icons'

export interface MenuItem {
  id: string
  label: string
  icon?: IconName
  /** Deletes or ends something: red. */
  danger?: boolean
  disabled?: boolean
  /** One of a set: marks the current choice. */
  checked?: boolean
  /** `data-test` of the item. */
  test?: string
}
</script>

<script setup lang="ts">
import { computed, useAttrs } from 'vue'
import { focusableIn } from '../../composables/focus'
import AIcon from '../AIcon/AIcon.vue'
import AIconButton, {
  type IconButtonSize,
  type IconButtonVariant,
} from '../AIconButton/AIconButton.vue'
import APopover from '../APopover/APopover.vue'

/**
 * The "⋯" button and the actions behind it. `select` comes after the menu has closed and focus is
 * back on the button, so a dialog opened by it returns focus there. The `head` slot is for what
 * the row had to shorten (a whole name), above the actions. Extra attributes (`data-test`) go to
 * the button.
 */
defineOptions({ inheritAttrs: false })
withDefaults(
  defineProps<{
    items: MenuItem[]
    /** Accessible name of the button and of the menu, e.g. "More actions with Hades II". */
    label: string
    icon?: IconName
    variant?: IconButtonVariant
    size?: IconButtonSize
    softDisabled?: boolean
    width?: number
    /** Teleport target, see APopover. */
    to?: string
  }>(),
  { icon: 'more', variant: 'secondary', size: 'lg', width: 260, to: 'body' },
)
const emit = defineEmits<{ select: [id: string] }>()

const attrs = useAttrs()
const buttonAttrs = computed(() => {
  const { class: _class, style: _style, ...rest } = attrs
  void _class
  void _style
  return rest
})

function pick(id: string, close: () => void) {
  close()
  emit('select', id)
}

/** Arrow keys, Home and End move between the actions; Tab and Escape are the popover's. */
function onKeydown(event: KeyboardEvent) {
  const steps: Record<string, (at: number, last: number) => number> = {
    ArrowDown: (at, last) => (at >= last ? 0 : at + 1),
    ArrowUp: (at, last) => (at <= 0 ? last : at - 1),
    Home: () => 0,
    End: (_, last) => last,
  }
  const step = steps[event.key]
  if (!step) return
  event.preventDefault()
  const items = focusableIn(event.currentTarget as HTMLElement)
  const at = items.indexOf(document.activeElement as HTMLElement)
  items[step(at, items.length - 1)]?.focus()
}
</script>

<template>
  <APopover
    class="a-menu"
    :class="attrs.class"
    :label="label"
    placement="bottom-end"
    :width="width"
    :to="to"
    cover
  >
    <template #trigger="{ toggle, triggerProps }">
      <AIconButton
        :icon="icon"
        :label="label"
        :variant="variant"
        :size="size"
        :soft-disabled="softDisabled"
        v-bind="{ ...buttonAttrs, ...triggerProps }"
        @click="toggle"
      />
    </template>
    <template #default="{ close }">
      <div v-if="$slots.head" class="a-menu__head"><slot name="head" /></div>
      <ul v-if="items.length" class="a-menu__list" @keydown="onKeydown">
        <li v-for="item in items" :key="item.id">
          <button
            type="button"
            class="a-menu__item"
            :class="{ 'a-menu__item--danger': item.danger }"
            :disabled="item.disabled"
            :aria-pressed="item.checked"
            :data-test="item.test"
            @click="pick(item.id, close)"
          >
            <AIcon v-if="item.icon" :name="item.icon" :size="18" />
            <span class="a-menu__label">{{ item.label }}</span>
            <AIcon v-if="item.checked" name="check" :size="18" class="a-menu__check" />
          </button>
        </li>
      </ul>
    </template>
  </APopover>
</template>

<style scoped>
.a-menu {
  flex: none;
}

.a-menu__head {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: var(--space-1);
  padding: var(--space-1) var(--space-1) var(--space-2);
}

.a-menu__head:has(+ .a-menu__list) {
  margin-bottom: var(--space-2);
  border-bottom: var(--border-width) solid var(--color-border);
}

.a-menu__list {
  display: flex;
  flex-direction: column;
  margin: calc(-1 * var(--space-1));
  padding: 0;
  list-style: none;
}

.a-menu__item {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  min-height: var(--control-height-md);
  padding: var(--space-1) var(--space-2);
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text);
  text-align: start;
}

.a-menu__item:hover:not(:disabled) {
  background: var(--color-surface-2);
}

.a-menu__item--danger {
  color: var(--color-danger);
}

.a-menu__item--danger:hover:not(:disabled) {
  background: var(--color-danger-soft);
}

.a-menu__item:disabled {
  color: var(--color-text-3);
}

.a-menu__check {
  margin-inline-start: auto;
  color: var(--color-accent-fg);
}

.a-menu__label {
  min-width: 0;
  overflow-wrap: anywhere;
}
</style>
