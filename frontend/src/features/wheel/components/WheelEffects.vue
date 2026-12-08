<script setup lang="ts">
import { onBeforeUnmount, ref } from 'vue'
import { cssVar } from '@/shared/ui'
import { cancelFrame, requestFrame } from '../frame'
import {
  celebrate as addCelebration,
  confettiAlpha,
  isEmpty,
  noParticles,
  shardAlpha,
  shatter as addShards,
  step,
  type ShardSource,
} from '../effects'

/**
 * A canvas over the wheel for its two moments: the winner (a ring and confetti) and a slice
 * leaving the wheel (shards). It reaches past the wheel so particles can fly out, and it only
 * runs frames while something is flying. Nothing happens with reduced motion.
 */
const props = defineProps<{ reduced?: boolean }>()

/** How far the canvas reaches past the wheel on each side, as a share of the wheel's size. */
const spread = 0.3

const canvas = ref<HTMLCanvasElement>()
let particles = noParticles()
let loop: number | undefined
let lastTick = 0

/** The canvas's size and the wheel's radius in CSS pixels. */
function measure(): { size: number; radius: number } {
  const size = canvas.value?.clientWidth ?? 0
  const wheel = size / (1 + 2 * spread)
  const ring = Math.max(4, wheel / 75)
  return { size, radius: Math.max(0, wheel / 2 - ring) }
}

function draw(size: number) {
  const el = canvas.value
  const ctx = el?.getContext('2d')
  if (!el || !ctx || size <= 0) return
  const dpr = Math.min(window.devicePixelRatio || 1, 2)
  const pixels = Math.round(size * dpr)
  if (el.width !== pixels) el.width = pixels
  if (el.height !== pixels) el.height = pixels
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
  ctx.clearRect(0, 0, size, size)
  ctx.translate(size / 2, size / 2)

  for (const ring of particles.rings) {
    ctx.globalAlpha = Math.max(0, ring.alpha)
    ctx.beginPath()
    ctx.arc(0, 0, ring.radius, 0, Math.PI * 2)
    ctx.lineWidth = ring.width
    ctx.strokeStyle = ring.colour
    ctx.stroke()
  }

  const edge = cssVar('--color-accent', el)
  for (const shard of particles.shards) {
    ctx.save()
    ctx.globalAlpha = shardAlpha(shard)
    ctx.translate(shard.x, shard.y)
    ctx.rotate(shard.rot)
    ctx.beginPath()
    shard.points.forEach((point, i) => {
      if (i === 0) ctx.moveTo(point.x, point.y)
      else ctx.lineTo(point.x, point.y)
    })
    ctx.closePath()
    ctx.fillStyle = shard.colour
    ctx.fill()
    ctx.lineWidth = 1.5
    ctx.strokeStyle = edge
    ctx.stroke()
    ctx.restore()
  }

  for (const c of particles.confetti) {
    ctx.save()
    ctx.globalAlpha = confettiAlpha(c)
    ctx.translate(c.x, c.y)
    ctx.rotate(c.rot)
    ctx.fillStyle = c.colour
    ctx.fillRect(-c.w / 2, -c.h / 2, c.w, c.h)
    ctx.restore()
  }
  ctx.globalAlpha = 1
}

function tick() {
  loop = undefined
  const t = performance.now()
  const { size, radius } = measure()
  step(particles, Math.min(0.05, (t - lastTick) / 1000), radius)
  lastTick = t
  draw(size)
  if (!isEmpty(particles)) loop = requestFrame(tick)
}

function wake() {
  if (loop !== undefined) return
  lastTick = performance.now()
  loop = requestFrame(tick)
}

/** The wheel picked a winner. */
function celebrate() {
  const el = canvas.value
  if (props.reduced || !el) return
  const wheel = [1, 2, 3, 4].map((n) => cssVar(`--color-wheel-${n}`, el)).filter(Boolean)
  const accent = cssVar('--color-accent', el)
  addCelebration(particles, measure().radius, {
    ring: accent,
    confetti: accent ? [accent, ...wheel] : wheel,
  })
  wake()
}

/** Pieces of the wheel break off. */
function shatter(pieces: readonly ShardSource[]) {
  if (props.reduced || !canvas.value || pieces.length === 0) return
  addShards(particles, measure().radius, pieces)
  wake()
}

onBeforeUnmount(() => {
  if (loop !== undefined) cancelFrame(loop)
  particles = noParticles()
})

defineExpose({ celebrate, shatter })
</script>

<template>
  <canvas ref="canvas" class="wheel-effects" aria-hidden="true" />
</template>

<style scoped>
.wheel-effects {
  position: absolute;
  /* `spread` in the script: 30 % of the wheel on every side. */
  inset: -30%;
  width: 160%;
  height: 160%;
  pointer-events: none;
}
</style>
