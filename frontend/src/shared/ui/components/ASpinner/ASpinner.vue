<script setup lang="ts">
withDefaults(defineProps<{ size?: number; label?: string }>(), { size: 16, label: undefined })
</script>

<template>
  <span
    class="a-spinner"
    :style="{ width: `${size}px`, height: `${size}px` }"
    :role="label ? 'status' : undefined"
    :aria-label="label"
    :aria-hidden="label ? undefined : 'true'"
  />
</template>

<style scoped>
.a-spinner {
  display: inline-block;
  flex: none;
  border-radius: var(--radius-pill);
  border: var(--border-width-strong) solid currentColor;
  border-right-color: transparent;
  animation: a-spin 0.8s linear infinite;
}
</style>
