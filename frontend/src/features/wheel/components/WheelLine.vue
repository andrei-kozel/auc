<script setup lang="ts">
import { ref, watch } from 'vue'
import type { WheelModel } from '../model'
import { segmentUnder } from '../geometry'

/**
 * The line above the wheel (WH-04, WH-07, WH-08): the lot under the pointer while the wheel turns
 * or has a single lot, else a text. The lot is read from the angle that is drawn, never from the
 * spin's result, and written past Vue, only when another lot comes under the pointer: nothing
 * renders per frame. It is not a live region: the result is announced by the page.
 */
const props = defineProps<{
  model: WheelModel
  /** Shown for a slot whose lot is gone. */
  missingName: string
  under: boolean
  text?: string
  /** Stays in view after a text that is too long ("7 lots"). */
  tail?: string
  /** `data-test` of the text. */
  test?: string
  /** Running text beside the wheel (wide page), not one line over it. */
  flow?: boolean
}>()

const el = ref<HTMLElement>()
let rotation = 0
let slot: number | undefined

function write(force = false) {
  const node = el.value
  if (!node) return
  const { segments, slots, total } = props.model
  const next = segmentUnder(segments, total, rotation)?.slot
  if (next === slot && !force) return
  slot = next
  node.textContent = next === undefined ? '' : slots[next]?.name || props.missingName
}

/** The wheel's angle as it is drawn now (degrees, clockwise). */
function follow(deg: number) {
  rotation = deg
  write()
}

// The line shows a lot from now on, or the wheel has other lots: written before the paint.
watch([el, () => props.model.signature], () => write(true), { flush: 'post' })

defineExpose({ follow })
</script>

<template>
  <p class="line" :class="{ 'line--under': under, 'line--flow': flow }" data-test="wheel-line">
    <span v-if="under" ref="el" class="line__text" data-test="wheel-under" />
    <span v-if="!under || test" class="line__text a-num" :data-test="test">{{ text }}</span>
    <span v-if="!under && tail" class="line__tail a-num">{{ tail }}</span>
  </p>
</template>

<style scoped>
.line {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  min-width: 0;
  height: 28px;
  color: var(--color-text-2);
  font-size: var(--font-size-base);
  white-space: nowrap;
}

.line__text {
  overflow: hidden;
  text-overflow: ellipsis;
}

.line__tail {
  flex: none;
  white-space: pre;
}

.line--under {
  color: var(--color-text);
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-medium);
}

/* A block, so that its lines follow the round wheel beside it (a float in WheelView). */
.line--flow {
  display: block;
  height: auto;
  color: var(--color-text);
  font-size: var(--font-size-lg);
  overflow-wrap: anywhere;
  white-space: normal;
}

.line--flow.line--under {
  font-size: var(--font-size-3xl);
}
</style>
