<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { cssVar, useTheme } from '@/shared/ui'
import { MaxLabelledSegments, MinLabelDeg, segmentDeg } from '../geometry'
import type { WheelModel } from '../model'
import { cancelFrame, requestFrame } from '../frame'

/**
 * The wheel (m2-design §8.2): one canvas drawn once per layout, size or theme change, and turned
 * with a CSS transform (`setRotation`), so a spin costs no redraws. Colours, font and ring come
 * from the design tokens. The pointer and hub are drawn by the parent on top.
 */
const props = defineProps<{
  model: WheelModel
  /** Accessible description of the wheel (e.g. "Wheel with 12 slices"). */
  label: string
  /** Shown for a slot whose lot is gone. */
  missingName: string
  /** Slot index to keep bright while the others are dimmed (the revealed winner). */
  focus?: number
}>()

/** Opacity of the slices that are not the focused winner (design "3 · Wheel"). */
const dimmedAlpha = 0.3

const canvas = ref<HTMLCanvasElement>()
const theme = useTheme()
let cssSize = 0
let drawQueued: number | undefined
let resizeObserver: ResizeObserver | undefined

function fitText(ctx: CanvasRenderingContext2D, text: string, width: number): string {
  if (width <= 0) return ''
  if (ctx.measureText(text).width <= width) return text
  const chars = [...text]
  let low = 0
  let high = chars.length
  while (low < high) {
    const mid = Math.ceil((low + high) / 2)
    if (ctx.measureText(`${chars.slice(0, mid).join('')}…`).width <= width) low = mid
    else high = mid - 1
  }
  return low > 0 ? `${chars.slice(0, low).join('')}…` : ''
}

function draw() {
  drawQueued = undefined
  const el = canvas.value
  if (!el || cssSize <= 0) return
  const ctx = el.getContext('2d')
  if (!ctx) return
  const dpr = Math.min(window.devicePixelRatio || 1, 2)
  const pixels = Math.round(cssSize * dpr)
  if (el.width !== pixels) el.width = pixels
  if (el.height !== pixels) el.height = pixels
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
  ctx.clearRect(0, 0, cssSize, cssSize)

  const root = el
  const fill = [1, 2, 3, 4].map((n) => cssVar(`--color-wheel-${n}`, root))
  const ink = [1, 2, 3, 4].map((n) => cssVar(`--color-on-wheel-${n}`, root))
  const surface = cssVar('--color-surface', root)
  const border = cssVar('--color-border', root)
  const font = cssVar('--font-sans', root) || 'sans-serif'

  const centre = cssSize / 2
  const ring = Math.max(4, cssSize / 75)
  const radius = centre - ring
  const hub = radius * 0.24
  const { model } = props

  ctx.beginPath()
  ctx.arc(centre, centre, radius + ring / 2, 0, Math.PI * 2)
  ctx.lineWidth = ring
  ctx.strokeStyle = border
  ctx.stroke()

  if (model.total <= 0 || model.segments.length === 0) {
    ctx.beginPath()
    ctx.arc(centre, centre, radius, 0, Math.PI * 2)
    ctx.fillStyle = cssVar('--color-surface-3', root)
    ctx.fill()
    return
  }

  const turn = Math.PI * 2
  const top = -Math.PI / 2
  const many = model.segments.length > MaxLabelledSegments
  const alphaOf = (slot: number) =>
    props.focus === undefined || slot === props.focus ? 1 : dimmedAlpha
  model.segments.forEach((segment, index) => {
    const colour = model.colours[index] ?? 1
    ctx.globalAlpha = alphaOf(segment.slot)
    const a0 = top + (segment.from / model.total) * turn
    const a1 = top + ((segment.from + segment.len) / model.total) * turn
    ctx.beginPath()
    ctx.moveTo(centre, centre)
    ctx.arc(centre, centre, radius, a0, a1)
    ctx.closePath()
    ctx.fillStyle = fill[colour - 1] ?? surface
    ctx.fill()
    if (!many && model.segments.length > 1) {
      ctx.lineWidth = 2
      ctx.strokeStyle = surface
      ctx.stroke()
    }
  })
  ctx.globalAlpha = 1

  if (many) return
  const fontSize = Math.max(11, Math.min(15, cssSize / 40))
  ctx.font = `600 ${fontSize}px ${font}`
  ctx.textAlign = 'right'
  ctx.textBaseline = 'middle'
  const room = radius - hub - fontSize * 1.5
  model.segments.forEach((segment, index) => {
    if (segmentDeg(segment, model.total) < MinLabelDeg) return
    const slot = model.slots[segment.slot]
    const text = fitText(ctx, slot?.name || props.missingName, room)
    if (!text) return
    const mid = top + ((segment.from + segment.len / 2) / model.total) * turn
    ctx.save()
    ctx.globalAlpha = alphaOf(segment.slot)
    ctx.translate(centre, centre)
    ctx.rotate(mid)
    ctx.fillStyle = ink[(model.colours[index] ?? 1) - 1] ?? border
    ctx.fillText(text, radius - fontSize * 0.8, 0)
    ctx.restore()
  })
}

/** At most one draw per animation frame, however many changes arrive. */
function queueDraw() {
  if (drawQueued !== undefined) return
  drawQueued = requestFrame(draw)
}

/** Turns the drawn wheel (degrees, clockwise); no redraw. */
function setRotation(deg: number) {
  const el = canvas.value
  if (el) el.style.transform = `rotate(${deg}deg)`
}

watch(() => [props.model.signature, props.focus], queueDraw)
watch([theme.theme, theme.palette], queueDraw)

/**
 * Browser zoom or a move to a screen with another pixel density changes devicePixelRatio, often
 * without a size change: redraw sharp for the new density (M3 review nit). The query matches
 * only the current ratio, so it is renewed on every change.
 */
let pixelRatioQuery: MediaQueryList | undefined
function watchPixelRatio() {
  pixelRatioQuery?.removeEventListener('change', onPixelRatioChange)
  pixelRatioQuery = undefined
  if (typeof window.matchMedia !== 'function') return
  pixelRatioQuery = window.matchMedia(`(resolution: ${window.devicePixelRatio || 1}dppx)`)
  pixelRatioQuery.addEventListener('change', onPixelRatioChange)
}
function onPixelRatioChange() {
  watchPixelRatio()
  queueDraw()
}

onMounted(() => {
  const el = canvas.value
  if (!el) return
  cssSize = el.clientWidth
  if (typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver((entries) => {
      const width = entries[0]?.contentRect.width ?? 0
      if (Math.abs(width - cssSize) < 0.5) return
      cssSize = width
      queueDraw()
    })
    resizeObserver.observe(el)
  }
  watchPixelRatio()
  queueDraw()
  // Fonts load after the first paint: redraw the labels once they are ready.
  void document.fonts?.ready.then(queueDraw)
})

onBeforeUnmount(() => {
  resizeObserver?.disconnect()
  pixelRatioQuery?.removeEventListener('change', onPixelRatioChange)
  if (drawQueued !== undefined) cancelFrame(drawQueued)
})

defineExpose({ setRotation, redraw: queueDraw })
</script>

<template>
  <canvas ref="canvas" class="wheel-canvas" role="img" :aria-label="label" />
</template>

<style scoped>
.wheel-canvas {
  display: block;
  width: 100%;
  aspect-ratio: 1;
  border-radius: 50%;
  will-change: transform;
}
</style>
