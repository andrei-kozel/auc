<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { cssVar, useTheme } from '@/shared/ui'
import { labelRoom, MaxLabelledSegments } from '../geometry'
import type { WheelModel } from '../model'
import { cancelFrame, requestFrame } from '../frame'
import type { ShardSource } from '../effects'
import { easeOutBack, removalOf, type Removal } from '../removal'

/**
 * The wheel (m2-design §8.2): one canvas drawn once per layout, size or theme change, and turned
 * with a CSS transform (`setRotation`), so a spin costs no redraws. Colours, font and ring come
 * from the design tokens. The pointer and hub are drawn by the parent on top.
 *
 * Two short animations redraw it every frame, and only while they run:
 * - the winner: the other slices dim and the winner flashes (`celebrate`);
 * - a slice leaves the wheel at rest (a lot or item removed): it flashes and shakes, breaks
 *   (`shatter` hands its pieces to the effects layer) and the others grow into the gap.
 * With `motion` off (reduced motion, a spin running) every change shows at once.
 */
const props = defineProps<{
  model: WheelModel
  /** Accessible description of the wheel (e.g. "Wheel with 12 slices"). */
  label: string
  /** Shown for a slot whose lot is gone. */
  missingName: string
  /** Slot index to keep bright while the others are dimmed (the revealed winner). */
  focus?: number
  /** Animate changes. Off with reduced motion and while the wheel spins. */
  motion?: boolean
}>()
const emit = defineEmits<{ shatter: [pieces: ShardSource[]] }>()

/** Opacity of the slices that are not the focused winner (design "3 · Wheel"). */
const dimmedAlpha = 0.3
/** Timings (ms). */
const DimMs = 320
const PulseMs = 900
const ImpactMs = 250
const ReflowDelayMs = 250
const ReflowMs = 650

const canvas = ref<HTMLCanvasElement>()
const theme = useTheme()
let cssSize = 0
let drawQueued: number | undefined
let resizeObserver: ResizeObserver | undefined
let rotationDeg = 0

/** Dimming of the slices other than `bright`: 0 none, 1 full; tweened between. */
const dim = {
  from: props.focus === undefined ? 0 : 1,
  to: props.focus === undefined ? 0 : 1,
  start: Number.NEGATIVE_INFINITY,
}
let bright = props.focus
let pulseStart: number | undefined

interface Elimination {
  start: number
  before: WheelModel
  after: WheelModel
  removal: Removal
  shattered: boolean
}
let elimination: Elimination | undefined
/** The model the wheel shows (or is animating to). */
let shown = props.model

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

/** One slice as drawn this frame. Angles are shares of a turn from 12 o'clock. */
interface Piece {
  a0: number
  a1: number
  /** Wheel colour 1..4, and the colour it is fading into. */
  colour: number
  fadeTo?: number
  fade: number
  name: string
  alpha: number
  /** Impact flash: a colour over the slice and a shake (px). */
  flash?: string
  shake: number
  /** Winner: a light wash (0..1) and an inner ring (0..1). */
  wash: number
  ring: number
}

function dimAt(now: number): number {
  const t = Math.min(1, Math.max(0, (now - dim.start) / DimMs))
  const eased = 1 - (1 - t) ** 3
  return dim.from + (dim.to - dim.from) * eased
}

function nameOf(model: WheelModel, slot: number): string {
  return model.slots[slot]?.name || props.missingName
}

/** The slices at rest, with the winner dimming and flash. */
function restingPieces(model: WheelModel, now: number): Piece[] {
  const level = dimAt(now)
  const pulse = pulseStart === undefined ? 0 : Math.max(0, 1 - (now - pulseStart) / PulseMs) ** 2
  const total = model.total
  return model.segments.map((segment, index) => {
    const isBright = bright !== undefined && segment.slot === bright
    return {
      a0: segment.from / total,
      a1: (segment.from + segment.len) / total,
      colour: model.colours[index] ?? 1,
      fade: 0,
      name: nameOf(model, segment.slot),
      alpha: isBright ? 1 : 1 - level * (1 - dimmedAlpha),
      shake: 0,
      wash: isBright ? pulse * 0.45 : 0,
      ring: isBright ? level : 0,
    }
  })
}

/** The slices while some leave the wheel: flash, gap, then the others grow into it. */
function eliminationPieces(e: Elimination, now: number, accent: string): Piece[] {
  const elapsed = now - e.start
  const { before, after, removal } = e
  if (elapsed < ImpactMs) {
    const removed = new Set(removal.removed)
    const flashOn = Math.sin((elapsed / ImpactMs) * Math.PI * 3) > 0
    return before.segments.map((segment, index) => ({
      a0: segment.from / before.total,
      a1: (segment.from + segment.len) / before.total,
      colour: before.colours[index] ?? 1,
      fade: 0,
      name: nameOf(before, segment.slot),
      alpha: 1,
      flash: removed.has(index) ? (flashOn ? 'rgb(255 255 255 / 0.65)' : accent) : undefined,
      shake: removed.has(index) ? 3 : 0,
      wash: 0,
      ring: 0,
    }))
  }
  const from = removal.from
  if (!from) return restingPieces(after, now)
  const t = Math.min(1, Math.max(0, (elapsed - ImpactMs - ReflowDelayMs) / ReflowMs))
  const grow = easeOutBack(t)
  return after.segments.map((segment, index) => {
    const old = before.segments[from[index] ?? 0]
    const o0 = old ? old.from / before.total : 0
    const o1 = old ? (old.from + old.len) / before.total : 0
    const n0 = segment.from / after.total
    const n1 = (segment.from + segment.len) / after.total
    const oldColour = before.colours[from[index] ?? 0] ?? 1
    const newColour = after.colours[index] ?? 1
    return {
      a0: o0 + (n0 - o0) * grow,
      a1: o1 + (n1 - o1) * grow,
      colour: oldColour,
      fadeTo: newColour === oldColour ? undefined : newColour,
      fade: t,
      name: nameOf(after, segment.slot),
      alpha: 1,
      shake: 0,
      wash: 0,
      ring: 0,
    }
  })
}

function eliminationDone(e: Elimination, now: number): boolean {
  const elapsed = now - e.start
  return e.removal.from ? elapsed >= ImpactMs + ReflowDelayMs + ReflowMs : elapsed >= ImpactMs
}

/** The removed pieces in canvas angles, turned with the wheel, for the effects layer. */
function shardSources(e: Elimination, fill: string[], surface: string): ShardSource[] {
  const turn = Math.PI * 2
  const offset = -Math.PI / 2 + (rotationDeg * Math.PI) / 180
  return e.removal.removed.map((index) => {
    const segment = e.before.segments[index]!
    return {
      a0: offset + (segment.from / e.before.total) * turn,
      a1: offset + ((segment.from + segment.len) / e.before.total) * turn,
      colour: fill[(e.before.colours[index] ?? 1) - 1] ?? surface,
    }
  })
}

/** Whether another frame is needed after this one. */
function draw(): boolean {
  drawQueued = undefined
  const el = canvas.value
  if (!el || cssSize <= 0) return false
  const ctx = el.getContext('2d')
  if (!ctx) return false
  const now = performance.now()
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
  const accent = cssVar('--color-accent', root)
  const font = cssVar('--font-sans', root) || 'sans-serif'

  const centre = cssSize / 2
  const ring = Math.max(4, cssSize / 75)
  const radius = centre - ring
  const hub = radius * 0.24

  ctx.beginPath()
  ctx.arc(centre, centre, radius + ring / 2, 0, Math.PI * 2)
  ctx.lineWidth = ring
  ctx.strokeStyle = border
  ctx.stroke()

  let e = elimination
  if (e && e.removal && !e.shattered && now - e.start >= ImpactMs) {
    e.shattered = true
    emit('shatter', shardSources(e, fill, surface))
  }
  if (e && eliminationDone(e, now)) {
    elimination = undefined
    e = undefined
  }
  const model = e ? e.before : shown
  const pieces = e ? eliminationPieces(e, now, accent) : restingPieces(shown, now)

  // The wheel's backing shows through the gap a removed slice leaves.
  ctx.beginPath()
  ctx.arc(centre, centre, radius, 0, Math.PI * 2)
  ctx.fillStyle = cssVar('--color-surface-3', root)
  ctx.fill()
  if (pieces.length === 0 || (!e && model.total <= 0)) return !!e

  const turn = Math.PI * 2
  const top = -Math.PI / 2
  const many = pieces.length > MaxLabelledSegments
  const outline = !many && pieces.length > 1
  for (const piece of pieces) {
    const a0 = top + piece.a0 * turn
    const a1 = top + piece.a1 * turn
    ctx.save()
    if (piece.shake) {
      ctx.translate(
        (Math.random() - 0.5) * 2 * piece.shake,
        (Math.random() - 0.5) * 2 * piece.shake,
      )
    }
    ctx.globalAlpha = piece.alpha
    ctx.beginPath()
    // A whole circle has no sides: no line from the centre.
    if (a1 - a0 < Math.PI * 2 - 1e-6) ctx.moveTo(centre, centre)
    ctx.arc(centre, centre, radius, a0, a1)
    ctx.closePath()
    ctx.fillStyle = fill[piece.colour - 1] ?? surface
    ctx.fill()
    if (piece.fadeTo && piece.fade > 0) {
      ctx.globalAlpha = piece.alpha * piece.fade
      ctx.fillStyle = fill[piece.fadeTo - 1] ?? surface
      ctx.fill()
      ctx.globalAlpha = piece.alpha
    }
    if (piece.flash) {
      ctx.fillStyle = piece.flash
      ctx.fill()
    }
    if (piece.wash > 0) {
      ctx.globalAlpha = piece.wash
      ctx.fillStyle = '#ffffff'
      ctx.fill()
      ctx.globalAlpha = piece.alpha
    }
    if (outline) {
      ctx.lineWidth = 2
      ctx.strokeStyle = surface
      ctx.stroke()
    }
    if (piece.ring > 0) {
      // Inside the slice only: clip, then a wide stroke shows half its width.
      ctx.clip()
      ctx.globalAlpha = 0.8 * piece.ring
      ctx.lineWidth = 6
      ctx.strokeStyle = ink[(piece.fadeTo ?? piece.colour) - 1] ?? border
      ctx.stroke()
    }
    ctx.restore()
  }
  ctx.globalAlpha = 1

  // One lot has the whole wheel: its name stands above it, not sideways at the bottom (WH-04).
  if (!many && model.slots.length > 1) {
    const fontSize = Math.max(12, Math.min(15, cssSize / 40))
    ctx.font = `600 ${fontSize}px ${font}`
    ctx.textAlign = 'right'
    ctx.textBaseline = 'middle'
    for (const piece of pieces) {
      const text = fitText(
        ctx,
        piece.name,
        labelRoom((piece.a1 - piece.a0) * 360, radius, hub, fontSize),
      )
      if (!text) continue
      const mid = top + ((piece.a0 + piece.a1) / 2) * turn
      ctx.save()
      ctx.translate(centre, centre)
      if (piece.shake) {
        ctx.translate(
          (Math.random() - 0.5) * 2 * piece.shake,
          (Math.random() - 0.5) * 2 * piece.shake,
        )
      }
      ctx.rotate(mid)
      const x = radius - fontSize * 0.8
      ctx.globalAlpha = piece.alpha * (piece.fadeTo ? 1 - piece.fade : 1)
      ctx.fillStyle = ink[piece.colour - 1] ?? border
      ctx.fillText(text, x, 0)
      if (piece.fadeTo && piece.fade > 0) {
        ctx.globalAlpha = piece.alpha * piece.fade
        ctx.fillStyle = ink[piece.fadeTo - 1] ?? border
        ctx.fillText(text, x, 0)
      }
      ctx.restore()
    }
    ctx.globalAlpha = 1
  }

  return (
    !!elimination ||
    now - dim.start < DimMs ||
    (pulseStart !== undefined && now - pulseStart < PulseMs)
  )
}

function frame() {
  if (draw()) drawQueued = requestFrame(frame)
}

/** At most one draw per animation frame, however many changes arrive. */
function queueDraw() {
  if (drawQueued !== undefined) return
  drawQueued = requestFrame(frame)
}

/** Turns the drawn wheel (degrees, clockwise); no redraw. */
function setRotation(deg: number) {
  rotationDeg = deg
  const el = canvas.value
  if (el) el.style.transform = `rotate(${deg}deg)`
}

/** Ends the animations at once (motion turned off, a spin started). */
function settle() {
  elimination = undefined
  pulseStart = undefined
  dim.from = dim.to
}

watch(
  () => props.model.signature,
  () => {
    const before = shown
    shown = props.model
    const removal = props.motion ? removalOf(before, props.model) : undefined
    elimination = removal
      ? { start: performance.now(), before, after: props.model, removal, shattered: false }
      : undefined
    queueDraw()
  },
)
watch(
  () => props.focus,
  (focus) => {
    if (focus !== undefined) bright = focus
    const target = focus === undefined ? 0 : 1
    dim.from = props.motion ? dimAt(performance.now()) : target
    dim.to = target
    dim.start = performance.now()
    queueDraw()
  },
)
watch(
  () => props.motion,
  (motion) => {
    if (motion) return
    settle()
    queueDraw()
  },
)
watch([theme.theme, theme.palette], queueDraw)

/** The winner was revealed: flash its slices (the dimming follows `focus`). */
function celebrate() {
  if (!props.motion) return
  pulseStart = performance.now()
  queueDraw()
}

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
  // Fonts load after the first paint: redraw the labels once they are ready, and again when a
  // label needs another file (the first Cyrillic name loads Onest).
  void document.fonts?.ready.then(queueDraw)
  document.fonts?.addEventListener?.('loadingdone', queueDraw)
})

onBeforeUnmount(() => {
  resizeObserver?.disconnect()
  document.fonts?.removeEventListener?.('loadingdone', queueDraw)
  pixelRatioQuery?.removeEventListener('change', onPixelRatioChange)
  if (drawQueued !== undefined) cancelFrame(drawQueued)
})

defineExpose({ setRotation, celebrate, redraw: queueDraw })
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
