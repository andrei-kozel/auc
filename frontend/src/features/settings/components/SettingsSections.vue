<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

/**
 * Links to the sections of the settings page: a column beside them on a wide screen; on a narrow
 * one a single row that scrolls sideways and stays on top. The section on screen is marked.
 */
const props = defineProps<{ items: { id: string; label: string }[] }>()

const { t } = useI18n()
const list = ref<HTMLElement>()
const current = ref(props.items[0]?.id)

/**
 * The link just followed stays marked until the user scrolls: the last sections are too close to
 * the end of the page to reach the top, so their position alone would mark another one.
 */
let followed = false

function follow(id: string) {
  followed = true
  current.value = id
}

function release() {
  followed = false
}

/** The last section whose top has passed the upper third of the screen; at the end, the last. */
function update() {
  if (followed) return
  const root = document.documentElement
  const line = window.innerHeight / 3
  const shown = props.items.filter((item) => document.getElementById(item.id))
  const atEnd = window.scrollY > 0 && window.scrollY + window.innerHeight >= root.scrollHeight - 2
  const passed = shown.filter(
    (item) => document.getElementById(item.id)!.getBoundingClientRect().top <= line,
  )
  current.value =
    (atEnd ? shown[shown.length - 1] : (passed[passed.length - 1] ?? shown[0]))?.id ?? current.value
}

let frame = 0
function onScroll() {
  if (frame) return
  frame = requestAnimationFrame(() => {
    frame = 0
    update()
  })
}

/** Brings the marked link into the row. Not scrollIntoView: that could move the page as well. */
watch(
  current,
  (id) => {
    const row = list.value
    const link = row?.querySelector<HTMLElement>(`a[href="#${id}"]`)
    if (!row || !link || row.scrollWidth <= row.clientWidth) return
    const box = link.getBoundingClientRect()
    const left = box.left - row.getBoundingClientRect().left + row.scrollLeft
    row.scrollTo({ left: left - (row.clientWidth - box.width) / 2 })
  },
  { flush: 'post' },
)

/** Sections appear once the settings have loaded, and grow: without a scroll event. */
let resized: ResizeObserver | undefined

const releasing = ['wheel', 'touchmove', 'keydown'] as const

onMounted(() => {
  window.addEventListener('scroll', onScroll, { passive: true })
  window.addEventListener('resize', onScroll)
  for (const type of releasing) window.addEventListener(type, release, { passive: true })
  if (typeof ResizeObserver !== 'undefined') {
    resized = new ResizeObserver(onScroll)
    resized.observe(document.body)
  }
  update()
})

onBeforeUnmount(() => {
  resized?.disconnect()
  window.removeEventListener('scroll', onScroll)
  window.removeEventListener('resize', onScroll)
  for (const type of releasing) window.removeEventListener(type, release)
  if (frame) cancelAnimationFrame(frame)
})
</script>

<template>
  <nav class="sections" :aria-label="t('settings.sections')" data-test="settings-sections">
    <div ref="list" class="sections__list">
      <a
        v-for="item in items"
        :key="item.id"
        :href="`#${item.id}`"
        class="sections__link"
        :class="{ 'sections__link--current': item.id === current }"
        :aria-current="item.id === current ? 'true' : undefined"
        @click="follow(item.id)"
        >{{ item.label }}</a
      >
    </div>
  </nav>
</template>

<style scoped>
.sections {
  position: sticky;
  top: var(--space-5);
  flex: 0 0 200px;
}

.sections__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.sections__link {
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  color: var(--color-text-2);
  font-weight: var(--font-weight-medium);
  text-decoration: none;
}

.sections__link:hover {
  background: var(--color-surface);
  color: var(--color-text);
}

.sections__link--current,
.sections__link--current:hover {
  background: var(--color-surface-2);
  color: var(--color-text);
}

/* Same breakpoint as the layout in SettingsView. */
@media (max-width: 920px) {
  .sections {
    top: 0;
    z-index: var(--z-sticky);
    flex: none;
    /* To both edges of the page, so that nothing shows beside the row while it is on top. */
    margin-inline: calc(-1 * var(--space-3));
    background: var(--color-bg);
  }

  .sections__list {
    flex-direction: row;
    padding: var(--space-2) var(--space-3);
    position: relative;
    overflow-x: auto;
    overscroll-behavior-x: contain;
    scrollbar-width: none;
    /* Fades out at the edges: there is more to scroll to. */
    mask-image: linear-gradient(
      to right,
      transparent,
      #000 var(--space-3),
      #000 calc(100% - var(--space-6)),
      transparent
    );
  }

  .sections__list::-webkit-scrollbar {
    display: none;
  }

  .sections__link {
    display: flex;
    flex: none;
    align-items: center;
    min-height: var(--touch-target-min);
    padding: 0 var(--space-4);
    border-radius: var(--radius-pill);
    background: var(--color-surface);
    white-space: nowrap;
  }

  .sections__link--current,
  .sections__link--current:hover {
    background: var(--color-accent);
    color: var(--color-on-accent);
  }
}
</style>
