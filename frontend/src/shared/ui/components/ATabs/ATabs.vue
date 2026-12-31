<script setup lang="ts" generic="T extends string">
import { nextTick, ref, useId } from 'vue'

export interface TabItem<V> {
  id: V
  label: string
  disabled?: boolean
  /** Small count shown after the label. */
  count?: number
}

const props = withDefaults(
  defineProps<{
    tabs: TabItem<T>[]
    /** Accessible name of the tab list. */
    label: string
    /** "auto" selects on arrow keys; "manual" moves focus and selects on Enter/Space. */
    activation?: 'auto' | 'manual'
  }>(),
  { activation: 'auto' },
)

const model = defineModel<T>({ required: true })
const uid = useId()
const tabEls = ref<HTMLButtonElement[]>([])
const tabId = (id: T) => `a-tabs-${uid}-tab-${id}`
const panelId = (id: T) => `a-tabs-${uid}-panel-${id}`

function focusAt(index: number) {
  const tab = props.tabs[index]
  if (!tab) return
  if (props.activation === 'auto') model.value = tab.id
  void nextTick(() => tabEls.value[index]?.focus())
}

function step(from: number, delta: number) {
  const n = props.tabs.length
  for (let i = 1; i <= n; i++) {
    const idx = (from + delta * i + n * n) % n
    if (!props.tabs[idx]?.disabled) return focusAt(idx)
  }
}

function onKeydown(event: KeyboardEvent, index: number) {
  const keys: Record<string, () => void> = {
    ArrowRight: () => step(index, 1),
    ArrowLeft: () => step(index, -1),
    Home: () => step(-1, 1),
    End: () => step(props.tabs.length, -1),
  }
  const action = keys[event.key]
  if (action) {
    event.preventDefault()
    action()
  }
}
</script>

<template>
  <div class="a-tabs">
    <div class="a-tabs__list" role="tablist" :aria-label="label">
      <button
        v-for="(tab, index) in tabs"
        :id="tabId(tab.id)"
        :key="tab.id"
        ref="tabEls"
        type="button"
        role="tab"
        class="a-tabs__tab"
        :aria-selected="tab.id === model"
        :aria-controls="panelId(tab.id)"
        :tabindex="tab.id === model ? 0 : -1"
        :disabled="tab.disabled"
        @click="model = tab.id"
        @keydown="onKeydown($event, index)"
      >
        {{ tab.label }}
        <span v-if="tab.count !== undefined" class="a-tabs__count a-num">{{ tab.count }}</span>
      </button>
    </div>
    <template v-for="tab in tabs" :key="tab.id">
      <div
        v-if="$slots[tab.id]"
        v-show="tab.id === model"
        :id="panelId(tab.id)"
        class="a-tabs__panel"
        role="tabpanel"
        :aria-labelledby="tabId(tab.id)"
        tabindex="0"
      >
        <slot :name="tab.id" />
      </div>
    </template>
  </div>
</template>

<style scoped>
.a-tabs__list {
  display: flex;
  gap: 18px;
  box-shadow: inset 0 calc(var(--border-width) * -1) 0 var(--color-border);
  position: relative;
  overflow-x: auto;
  overflow-y: hidden;
}

.a-tabs__tab {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1-5);
  flex: none;
  height: var(--space-10);
  padding: 0;
  border: 0;
  border-bottom: var(--border-width-strong) solid transparent;
  background: transparent;
  color: var(--color-text-2);
  font-weight: var(--font-weight-medium);
  transition:
    color var(--duration-fast) var(--ease-standard),
    border-color var(--duration-fast) var(--ease-standard);
}

.a-tabs__tab:hover:not(:disabled) {
  color: var(--color-text);
}

.a-tabs__tab[aria-selected='true'] {
  color: var(--color-text);
  font-weight: var(--font-weight-medium);
  border-bottom-color: var(--color-accent);
}

.a-tabs__tab:disabled {
  color: var(--color-text-3);
}

.a-tabs__tab:focus-visible {
  outline-offset: calc(var(--focus-ring-width) * -1);
  border-radius: var(--radius-xs);
}

.a-tabs__count {
  min-width: 20px;
  height: 20px;
  padding: 0 var(--space-1-5);
  border-radius: var(--radius-pill);
  background: var(--color-surface-2);
  color: var(--color-text-2);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  line-height: 20px;
}

@media (pointer: coarse) {
  .a-tabs__tab {
    height: var(--touch-target-min);
  }
}

.a-tabs__panel {
  padding-top: var(--space-4);
}

.a-tabs__panel:focus-visible {
  outline-offset: var(--focus-ring-offset);
}
</style>
