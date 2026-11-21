<script setup lang="ts">
import { computed } from 'vue'
import { icons, type IconName } from '../../icons/icons'

const props = withDefaults(
  defineProps<{
    name: IconName
    /** Pixel size or a CSS length. */
    size?: number | string
    /** Accessible name. Without it the icon is decorative (aria-hidden). */
    label?: string
    strokeWidth?: number
  }>(),
  { size: 16, label: undefined, strokeWidth: 1.8 },
)

const shapes = computed(() => icons[props.name])
const dimension = computed(() => (typeof props.size === 'number' ? `${props.size}px` : props.size))
</script>

<template>
  <svg
    class="a-icon"
    viewBox="0 0 24 24"
    :width="dimension"
    :height="dimension"
    fill="none"
    stroke="currentColor"
    :stroke-width="strokeWidth"
    stroke-linecap="round"
    stroke-linejoin="round"
    :role="label ? 'img' : undefined"
    :aria-label="label"
    :aria-hidden="label ? undefined : 'true'"
    focusable="false"
  >
    <template v-for="(s, i) in shapes" :key="i">
      <path v-if="s.t === 'path'" :d="s.d" :fill="s.fill ? 'currentColor' : undefined" />
      <circle
        v-else-if="s.t === 'circle'"
        :cx="s.cx"
        :cy="s.cy"
        :r="s.r"
        :fill="s.fill ? 'currentColor' : undefined"
      />
      <rect
        v-else
        :x="s.x"
        :y="s.y"
        :width="s.w"
        :height="s.h"
        :rx="s.rx"
        :fill="s.fill ? 'currentColor' : undefined"
      />
    </template>
  </svg>
</template>

<style scoped>
.a-icon {
  flex: none;
  display: inline-block;
  vertical-align: middle;
}
</style>
