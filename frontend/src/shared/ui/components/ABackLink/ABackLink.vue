<script setup lang="ts">
import { computed, type Component } from 'vue'
import { RouterLink, type RouteLocationRaw } from 'vue-router'
import AIcon from '../AIcon/AIcon.vue'

/**
 * The way back at the top of a page: "‹ All auctions". One look everywhere, a full-size target,
 * no underline. Without `to` it is a button (`click`), for a page that only switches its view.
 */
const props = withDefaults(
  defineProps<{
    label: string
    to?: RouteLocationRaw
    /** Only "‹" is drawn, in a header that is one line high; the label is its name. */
    iconOnly?: boolean
  }>(),
  { to: undefined },
)
const tag = computed<Component | string>(() => (props.to === undefined ? 'button' : RouterLink))
const target = computed(() => (props.to === undefined ? { type: 'button' } : { to: props.to }))
const emit = defineEmits<{ click: [event: MouseEvent] }>()
</script>

<template>
  <component
    :is="tag"
    v-bind="target"
    class="a-back-link"
    :class="{ 'a-back-link--icon': iconOnly }"
    :aria-label="iconOnly ? label : undefined"
    @click="emit('click', $event)"
  >
    <AIcon name="chevron-left" :size="18" />
    <template v-if="!iconOnly">{{ label }}</template>
  </component>
</template>

<style scoped>
.a-back-link {
  display: inline-flex;
  align-items: center;
  align-self: flex-start;
  gap: var(--space-1);
  min-height: var(--touch-target-min);
  /* The arrow's own empty edge: the stroke lines up with the text under it. */
  margin-inline-start: calc(-1 * var(--space-1-5));
  padding: 0 var(--space-2) 0 0;
  border: 0;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--color-text-2);
  font-weight: var(--font-weight-medium);
  text-align: start;
  text-decoration: none;
}

.a-back-link:hover {
  color: var(--color-text);
}

.a-back-link--icon {
  flex: none;
  align-self: auto;
  justify-content: center;
  width: var(--touch-target-min);
  margin-inline-start: 0;
  padding: 0;
  color: var(--color-text);
}
</style>
