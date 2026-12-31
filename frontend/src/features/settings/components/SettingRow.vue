<script setup lang="ts">
/** One settings row (design 7): title and description on the left, the control on the right. */
defineProps<{ title?: string; description?: string }>()
</script>

<template>
  <div class="setting-row">
    <div v-if="title" class="setting-row__text">
      <p class="setting-row__title" aria-hidden="true">{{ title }}</p>
      <p v-if="description" class="setting-row__description">{{ description }}</p>
    </div>
    <div class="setting-row__control" :class="{ 'setting-row__control--full': !title }">
      <slot />
    </div>
  </div>
</template>

<style scoped>
.setting-row {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--space-3) var(--space-6);
  padding: var(--space-4) 0;
  border-top: 1px solid var(--color-border);
}

.setting-row__text {
  flex: 1 1 280px;
  min-width: 0;
}

.setting-row__title {
  font-weight: var(--font-weight-medium);
}

.setting-row__description {
  margin-top: var(--space-0-5);
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.setting-row__control.setting-row__control--full {
  flex: 1 1 100%;
}

.setting-row__control {
  display: flex;
  flex: 0 1 300px;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
}

/* Three choices share the narrow column. */
.setting-row__control :deep(.a-segmented__item) {
  padding-inline: var(--space-3);
}

/* One column on a phone: the control takes the row like the text above it. */
@media (max-width: 640px) {
  .setting-row__control {
    flex: 1 1 100%;
  }
}
</style>
