<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { WheelModel } from '../model'
import { cancelFrame, requestFrame } from '../frame'
import { atRest, edgeAngles, edgesPassed, kick, restingPointer, step } from '../pointerPhysics'

/**
 * The pointer above the wheel. Still at rest; during a spin each slice edge that passes under
 * it flicks it like a flapper, and a spring brings it back (`pointerPhysics.ts`). The parent
 * feeds it the wheel's angle every frame with `follow`. No motion with reduced motion.
 */
const props = defineProps<{
  model: WheelModel
  reduced?: boolean
}>()

/** One frame turning the wheel more than this is a jump (joined mid-spin, replay), not motion. */
const jumpDeg = 120

const el = ref<HTMLElement>()
const edges = computed(() => edgeAngles(props.model))
const state = restingPointer()
let previous: { rotation: number; at: number } | undefined
let loop: number | undefined
let lastTick = 0

function render() {
  if (el.value) el.value.style.transform = state.angle ? `rotate(${state.angle.toFixed(2)}deg)` : ''
}

function tick() {
  loop = undefined
  const t = performance.now()
  step(state, Math.min(0.05, (t - lastTick) / 1000))
  lastTick = t
  if (atRest(state)) {
    state.angle = 0
    state.velocity = 0
  } else {
    loop = requestFrame(tick)
  }
  render()
}

function wake() {
  if (loop !== undefined) return
  lastTick = performance.now()
  loop = requestFrame(tick)
}

/** The wheel's angle this frame (degrees, clockwise). */
function follow(rotation: number) {
  const at = performance.now()
  const before = previous
  previous = { rotation, at }
  if (props.reduced || !before) return
  const delta = rotation - before.rotation
  const dt = (at - before.at) / 1000
  if (delta === 0 || Math.abs(delta) > jumpDeg || dt <= 0 || dt > 0.25) return
  const crossed = edgesPassed(edges.value, rotation) - edgesPassed(edges.value, before.rotation)
  if (crossed === 0) return
  kick(state, Math.abs(delta) / dt, crossed > 0 ? 1 : -1)
  wake()
}

// New slices (a spin's layout, edits): the last angle no longer says which edges were passed.
watch(edges, () => {
  previous = undefined
})

watch(
  () => props.reduced,
  (reduced) => {
    if (!reduced) return
    state.angle = 0
    state.velocity = 0
    render()
  },
)

/** The wheel stopped on the winner: the pointer taps down once. */
function dip() {
  const node = el.value
  if (props.reduced || !node || typeof node.animate !== 'function') return
  node.animate([{ translate: '0 6px' }, { translate: '0 0' }], {
    duration: 280,
    easing: 'cubic-bezier(0.2, 0, 0, 1)',
  })
}

onBeforeUnmount(() => {
  if (loop !== undefined) cancelFrame(loop)
})

defineExpose({ follow, dip })
</script>

<template>
  <span ref="el" class="pointer" aria-hidden="true">
    <svg viewBox="0 0 44 52" width="44" height="52">
      <path class="pointer__body" d="M22 50 L4 8 Q22 -2 40 8 Z" />
      <circle class="pointer__pin" cx="22" cy="9" r="3.5" />
    </svg>
  </span>
</template>

<style scoped>
.pointer {
  position: absolute;
  top: -14px;
  left: 50%;
  width: 44px;
  margin-left: -22px;
  /* The hinge: the pin near the top, so the tip swings. */
  transform-origin: 50% 9px;
  filter: drop-shadow(0 3px 4px rgb(0 0 0 / 0.3));
  will-change: transform;
}

.pointer svg {
  display: block;
}

.pointer__body {
  fill: var(--color-text);
  stroke: var(--color-surface);
  stroke-width: 3;
  stroke-linejoin: round;
}

.pointer__pin {
  fill: var(--color-surface);
}
</style>
