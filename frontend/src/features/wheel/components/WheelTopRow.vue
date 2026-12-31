<script setup lang="ts" generic="T extends string">
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { AIcon, AMenu, ASegmented, type MenuItem } from '@/shared/ui'

/**
 * The top row of the wheel page on a phone (WH-01): back, whose wheel it is, and "⋯" with
 * everything that is not needed for the next spin. The page's title is there for screen readers.
 */
defineProps<{
  sources: { value: T; label: string; disabled?: boolean }[]
  menu: MenuItem[]
}>()
const source = defineModel<T>({ required: true })
const emit = defineEmits<{ select: [id: string] }>()

const { t } = useI18n()
</script>

<template>
  <header class="top">
    <h1 class="a-visually-hidden">{{ t('wheel.title') }}</h1>
    <RouterLink to="/" class="top__back" :aria-label="t('wheel.backToBoard')">
      <AIcon name="chevron-left" :size="18" />
    </RouterLink>
    <ASegmented
      v-model="source"
      :options="sources"
      :label="t('wheel.sourceLabel')"
      block
      class="top__source"
      data-test="wheel-source"
    />
    <AMenu
      :items="menu"
      :label="t('wheelGame.bar.more')"
      data-test="wheel-more"
      @select="emit('select', $event)"
    />
  </header>
</template>

<style scoped>
.top {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}

.top__back {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: var(--control-height-md);
  height: var(--control-height-md);
  border: var(--border-width) solid var(--color-border);
  border-radius: var(--radius-control);
  background: var(--color-surface);
  color: var(--color-text);
}

/* As high as the buttons beside it, and each half is a full-size target: the frame around the
   chosen one is part of it. */
.top__source {
  flex: 1 1 auto;
  flex-wrap: nowrap;
  min-width: 0;
  gap: 0;
  padding: 0;
}

.top__source :deep(.a-segmented__item) {
  min-width: 0;
  padding-inline: var(--space-1);
  border: var(--space-1) solid transparent;
  border-radius: var(--radius-md);
  background-clip: padding-box;
}

.top__source :deep(.a-segmented__item[aria-checked='true']) {
  box-shadow: none;
}
</style>
