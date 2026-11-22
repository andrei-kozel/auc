<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { CenterImage, CenterImageBuiltin } from '@/shared/api/contract'
import { CenterImageBuiltins } from '@/shared/api/contract'
import { validCentreUrl } from '../centreUrl'
import logo from '../assets/centre/logo.svg'
import star from '../assets/centre/star.svg'
import crown from '../assets/centre/crown.svg'
import gift from '../assets/centre/gift.svg'
import trophy from '../assets/centre/trophy.svg'
import dice from '../assets/centre/dice.svg'

/**
 * The wheel's centre image (m2-design §8.3): a built-in image drawn in the accent colour, or
 * the streamer's https image. A URL that fails to load, or does not load within 5 s, falls back
 * to the built-in logo and emits `failed` (the settings preview says so). Only privileged pages
 * render a URL image (never public pages: no proxy, the browser contacts that host).
 */
const props = withDefaults(
  defineProps<{
    image: CenterImage
    /** Wait this long for a URL image before falling back (ms). */
    timeoutMs?: number
  }>(),
  { timeoutMs: 5000 },
)
const emit = defineEmits<{ failed: []; loaded: [] }>()

const sources: Record<CenterImageBuiltin, string> = { logo, star, crown, gift, trophy, dice }

const failed = ref(false)
const loaded = ref(false)
let timer: ReturnType<typeof setTimeout> | undefined

function isBuiltin(value: string | undefined): value is CenterImageBuiltin {
  return (CenterImageBuiltins as readonly string[]).includes(value ?? '')
}

// The settings rule again (M3 review L22): a stored value the server would refuse never loads.
const url = computed(() =>
  props.image.kind === 'url' && validCentreUrl(props.image.url ?? '')
    ? (props.image.url ?? '')
    : '',
)
const builtin = computed<CenterImageBuiltin | undefined>(() => {
  if (props.image.kind === 'none') return undefined
  if (url.value && !failed.value) return undefined
  if (props.image.kind === 'builtin' && isBuiltin(props.image.builtin)) return props.image.builtin
  return 'logo'
})
const maskStyle = computed(() => {
  const name = builtin.value
  return name ? { maskImage: `url("${sources[name]}")` } : undefined
})

function fail() {
  clearTimeout(timer)
  if (failed.value || loaded.value) return
  failed.value = true
  emit('failed')
}

function onLoad() {
  clearTimeout(timer)
  if (failed.value) return
  loaded.value = true
  emit('loaded')
}

watch(
  url,
  (next) => {
    clearTimeout(timer)
    failed.value = false
    loaded.value = false
    if (next) timer = setTimeout(fail, props.timeoutMs)
  },
  { immediate: true },
)

onBeforeUnmount(() => clearTimeout(timer))
</script>

<template>
  <span class="centre-image" :data-state="builtin ?? (url ? 'url' : 'none')">
    <img
      v-if="url && !failed"
      :key="url"
      class="centre-image__img"
      :src="url"
      alt=""
      referrerpolicy="no-referrer"
      decoding="async"
      @load="onLoad"
      @error="fail"
    />
    <span v-else-if="maskStyle" class="centre-image__mask" :style="maskStyle" aria-hidden="true" />
  </span>
</template>

<style scoped>
.centre-image {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 100%;
  overflow: hidden;
  border-radius: 50%;
}

.centre-image__img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.centre-image__mask {
  width: 62%;
  height: 62%;
  background: var(--color-accent-fg);
  mask-position: center;
  mask-repeat: no-repeat;
  mask-size: contain;
}
</style>
