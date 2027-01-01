<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, toRaw, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AInput, ASegmented, AStepper, ASwitch } from '@/shared/ui'
import {
  CenterImageBuiltins,
  MaxCenterImageUrlLength,
  MaxDividing,
  MaxRoundMs,
  MaxSpinMs,
  MinRoundMs,
  MinSpinMs,
  type CenterImage as CenterImageSetting,
  type WheelSettings,
} from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import CenterImage from '@/features/wheel/components/CenterImage.vue'
import { validCentreUrl } from '@/features/wheel/centreUrl'
import FormatPicker from '@/features/wheel/components/FormatPicker.vue'
import { wheelOptionsOf, type WheelOptions } from '@/features/wheel/wheelOptions'
import SettingRow from './SettingRow.vue'

/**
 * Settings → Wheel (M2-03): the format first, as the wheel page chooses it here (M7-01, M7-02); spin duration (fixed or random range), dividing 1–8 and the centre image (built-in or an
 * https address with a live preview); rounds of wheel games and verifiable random (M7-03). Edits
 * the settings draft; emits `valid` like the other sections.
 */
const props = defineProps<{
  /** Changes when the draft is replaced wholesale (discard, use the other tab's settings). */
  resetKey?: number
  /** A spin or a game is on (from the wheel page): the format cannot change now. */
  formatLocked?: boolean
}>()
const model = defineModel<WheelSettings>({ required: true })
const emit = defineEmits<{ valid: [ok: boolean] }>()

const { t } = useI18n()
const fmt = useFormat()
const minSeconds = MinSpinMs / 1000
const maxSeconds = MaxSpinMs / 1000

function patch(change: (draft: WheelSettings) => void) {
  // The settings draft is deeply reactive: clone the raw object (a Proxy can't be cloned).
  const draft = structuredClone(toRaw(model.value)) as WheelSettings
  change(draft)
  model.value = draft
}

const mode = computed({
  get: () => (model.value.duration.mode === 'random' ? 'random' : 'fixed'),
  set: (value: 'fixed' | 'random') =>
    patch((d) => {
      d.duration.mode = value
      // The server checks the range in either mode (M3 review M18): leaving Random with an
      // inverted range must not hide an error the user can no longer see or fix.
      if (value === 'fixed' && d.duration.maxMs < d.duration.minMs)
        d.duration.maxMs = d.duration.minMs
    }),
})
const modeOptions = computed(() => [
  { value: 'fixed' as const, label: t('wheelSettings.fixed') },
  { value: 'random' as const, label: t('wheelSettings.random') },
])

function seconds(key: 'fixedMs' | 'minMs' | 'maxMs') {
  return computed({
    get: () => Math.round(model.value.duration[key] / 1000),
    set: (value: number) => patch((d) => (d.duration[key] = value * 1000)),
  })
}
const fixedSeconds = seconds('fixedMs')
const minRandom = seconds('minMs')
const maxRandom = seconds('maxMs')
/** Checked in either mode, as the server does (the message shows in either mode too). */
const rangeInvalid = computed(() => model.value.duration.maxMs < model.value.duration.minMs)
const secondsText = (n: number) => t('wheelSettings.secondsValue', { n: fmt.num(n) })

const dividing = computed({
  get: () => model.value.dividing,
  set: (value: number) => patch((d) => (d.dividing = value)),
})
const dividingText = (n: number) =>
  n <= 1 ? t('wheelSettings.dividingOff') : t('wheelSettings.dividingValue', { n })

// ── wheel games and verifiable random ──
const options = computed<WheelOptions>(() => wheelOptionsOf(model.value))
const roundSeconds = computed({
  get: () => Math.round(model.value.roundMs / 1000),
  set: (value: number) => patch((d) => (d.roundMs = value * 1000)),
})
function flag(key: 'autoNext' | 'hideOut' | 'verifiable') {
  return computed({
    get: () => model.value[key],
    set: (value: boolean) => patch((d) => (d[key] = value)),
  })
}
const autoNext = flag('autoNext')
const hideOut = flag('hideOut')
const verifiable = flag('verifiable')

// ── centre image ──
type Kind = 'none' | 'builtin' | 'url'
const kind = computed<Kind>({
  get: () => {
    const value = model.value.centerImage.kind
    return value === 'none' || value === 'url' ? value : 'builtin'
  },
  set: (value) =>
    patch((d) => {
      d.centerImage.kind = value
      if (value === 'builtin' && !d.centerImage.builtin) d.centerImage.builtin = 'logo'
    }),
})
const kindOptions = computed(() => [
  { value: 'builtin' as const, label: t('wheelSettings.kindBuiltin') },
  { value: 'url' as const, label: t('wheelSettings.kindUrl') },
  { value: 'none' as const, label: t('wheelSettings.kindNone') },
])

function pickBuiltin(id: string) {
  patch((d) => (d.centerImage.builtin = id))
}

const urlText = ref(model.value.centerImage.url ?? '')
watch(
  () => model.value.centerImage.url,
  (url) => {
    if ((url ?? '') !== urlText.value.trim()) urlText.value = url ?? ''
  },
)
const urlValid = computed(() => validCentreUrl(urlText.value.trim()))
const urlError = computed(() => {
  if (kind.value !== 'url' || urlValid.value) return undefined
  // An empty address blocks saving too: say so where it is (M3 review M18).
  if (urlText.value.trim() === '') return t('wheelSettings.urlRequired')
  return t('wheelSettings.urlInvalid', { max: fmt.num(MaxCenterImageUrlLength) })
})
watch(urlText, (text) => {
  const url = text.trim()
  if (validCentreUrl(url) && url !== model.value.centerImage.url)
    patch((d) => (d.centerImage.url = url))
})

const urlInvalid = computed(() => kind.value === 'url' && !urlValid.value)
watch([rangeInvalid, urlInvalid], ([range, url]) => emit('valid', !range && !url), {
  immediate: true,
})

// The draft was replaced: drop an address that was being typed and report validity again (the
// parent cleared its list of invalid sections).
watch(
  () => props.resetKey,
  async () => {
    urlText.value = model.value.centerImage.url ?? ''
    await nextTick()
    emit('valid', !rangeInvalid.value && !urlInvalid.value)
  },
)

/**
 * The preview loads only a complete, valid https address, and only once typing paused, so the
 * browser does not request every prefix of the URL.
 */
const previewDelayMs = 500
const previewUrl = ref(urlValid.value ? urlText.value.trim() : '')
let previewTimer: ReturnType<typeof setTimeout> | undefined
watch(urlText, (text) => {
  clearTimeout(previewTimer)
  const url = text.trim()
  if (!validCentreUrl(url)) {
    previewUrl.value = ''
    return
  }
  previewTimer = setTimeout(() => (previewUrl.value = url), previewDelayMs)
})
onBeforeUnmount(() => clearTimeout(previewTimer))

/** The preview image's load result: only for the URL kind. */
const previewState = ref<'loading' | 'loaded' | 'failed'>('loading')
const preview = computed<CenterImageSetting>(() => ({ kind: 'url', url: previewUrl.value }))
watch(previewUrl, () => (previewState.value = 'loading'))
</script>

<template>
  <div class="wheel-settings">
    <SettingRow
      :title="t('wheelGame.settings.formatTitle')"
      :description="t('wheelGame.settings.formatHint')"
    >
      <p
        v-if="formatLocked"
        class="wheel-settings__ok"
        role="status"
        data-test="wheel-format-locked"
      >
        {{ t('wheelGame.settings.formatLocked') }}
      </p>
      <FormatPicker
        :options="options"
        :locked="formatLocked"
        @change="patch((d) => Object.assign(d, $event))"
      />
    </SettingRow>

    <SettingRow
      :title="t('wheelSettings.durationTitle')"
      :description="t('wheelSettings.durationHint')"
    >
      <ASegmented
        v-model="mode"
        :options="modeOptions"
        :label="t('wheelSettings.modeLabel')"
        size="sm"
        :stack="290"
        data-test="wheel-duration-mode"
      />
      <AStepper
        v-if="mode === 'fixed'"
        v-model="fixedSeconds"
        :label="t('wheelSettings.seconds')"
        :decrease-label="t('wheelSettings.shorter')"
        :increase-label="t('wheelSettings.longer')"
        :min="minSeconds"
        :max="maxSeconds"
        :format="secondsText"
        data-test="wheel-fixed"
      />
      <template v-else>
        <AStepper
          v-model="minRandom"
          :label="t('wheelSettings.minSeconds')"
          :decrease-label="t('wheelSettings.shorter')"
          :increase-label="t('wheelSettings.longer')"
          :min="minSeconds"
          :max="maxSeconds"
          :format="secondsText"
          data-test="wheel-min"
        />
        <AStepper
          v-model="maxRandom"
          :label="t('wheelSettings.maxSeconds')"
          :decrease-label="t('wheelSettings.shorter')"
          :increase-label="t('wheelSettings.longer')"
          :min="minSeconds"
          :max="maxSeconds"
          :format="secondsText"
          data-test="wheel-max"
        />
      </template>
      <p
        v-if="rangeInvalid"
        class="wheel-settings__error"
        role="alert"
        data-test="wheel-range-error"
      >
        {{ t('wheelSettings.rangeError') }}
      </p>
    </SettingRow>

    <SettingRow
      :title="t('wheelSettings.dividingTitle')"
      :description="t('wheelSettings.dividingHint')"
    >
      <AStepper
        v-model="dividing"
        :label="t('wheelSettings.dividingLabel')"
        :decrease-label="t('wheelSettings.fewer')"
        :increase-label="t('wheelSettings.more')"
        :min="1"
        :max="MaxDividing"
        :format="dividingText"
        data-test="wheel-dividing"
      />
    </SettingRow>

    <SettingRow
      :title="t('wheelSettings.centreTitle')"
      :description="t('wheelSettings.centreHint')"
    >
      <ASegmented
        v-model="kind"
        :options="kindOptions"
        :label="t('wheelSettings.kindLabel')"
        size="sm"
        :stack="290"
        data-test="wheel-centre-kind"
      />
      <fieldset v-if="kind === 'builtin'" class="wheel-settings__builtins">
        <legend class="a-visually-hidden">{{ t('wheelSettings.builtinLabel') }}</legend>
        <label
          v-for="id in CenterImageBuiltins"
          :key="id"
          class="wheel-settings__builtin"
          :class="{ 'wheel-settings__builtin--on': model.centerImage.builtin === id }"
        >
          <input
            type="radio"
            name="wheel-centre-builtin"
            class="a-visually-hidden"
            :value="id"
            :checked="model.centerImage.builtin === id"
            :data-test="`wheel-builtin-${id}`"
            @change="pickBuiltin(id)"
          />
          <span class="wheel-settings__thumb" aria-hidden="true">
            <CenterImage :image="{ kind: 'builtin', builtin: id }" />
          </span>
          <span class="wheel-settings__name">{{ t(`wheelSettings.builtins.${id}`) }}</span>
        </label>
      </fieldset>
      <template v-else-if="kind === 'url'">
        <AInput
          v-model="urlText"
          type="url"
          :label="t('wheelSettings.urlLabel')"
          :placeholder="t('wheelSettings.urlPlaceholder')"
          :error="urlError"
          :maxlength="MaxCenterImageUrlLength"
          size="sm"
          data-test="wheel-centre-url"
        />
        <div v-if="urlValid && previewUrl" class="wheel-settings__preview">
          <span class="wheel-settings__hub">
            <CenterImage
              :image="preview"
              @loaded="previewState = 'loaded'"
              @failed="previewState = 'failed'"
            />
          </span>
          <p
            v-if="previewState === 'failed'"
            class="wheel-settings__error"
            role="status"
            data-test="wheel-centre-failed"
          >
            {{ t('wheelSettings.previewFailed') }}
          </p>
          <p v-else-if="previewState === 'loaded'" class="wheel-settings__ok" role="status">
            {{ t('wheelSettings.previewLoaded') }}
          </p>
        </div>
      </template>
    </SettingRow>

    <SettingRow
      :title="t('wheelGame.settings.roundTitle')"
      :description="t('wheelGame.settings.roundHint')"
    >
      <AStepper
        v-model="roundSeconds"
        :label="t('wheelGame.settings.roundLabel')"
        :decrease-label="t('wheelSettings.shorter')"
        :increase-label="t('wheelSettings.longer')"
        :min="MinRoundMs / 1000"
        :max="MaxRoundMs / 1000"
        :format="secondsText"
        data-test="wheel-round"
      />
    </SettingRow>

    <SettingRow :title="t('wheelGame.settings.gameTitle')">
      <ASwitch
        v-model="autoNext"
        :label="t('wheelGame.settings.autoNext')"
        :description="t('wheelGame.settings.autoNextHint')"
        data-test="wheel-auto-next"
      />
      <ASwitch
        v-model="hideOut"
        :label="t('wheelGame.settings.hideOut')"
        :description="t('wheelGame.settings.hideOutHint')"
        data-test="wheel-hide-out"
      />
    </SettingRow>

    <SettingRow
      :title="t('wheelGame.settings.verifiableTitle')"
      :description="t('wheelGame.settings.verifiableHint')"
    >
      <ASwitch
        v-model="verifiable"
        :label="t('wheelGame.settings.verifiable')"
        :description="t('wheelGame.settings.verifiableWarning')"
        data-test="wheel-verifiable"
      />
    </SettingRow>
  </div>
</template>

<style scoped>
.wheel-settings {
  display: flex;
  flex-direction: column;
}

.wheel-settings__error {
  color: var(--color-danger);
  font-size: var(--font-size-md);
}

.wheel-settings__ok {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.wheel-settings__builtins {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  border: 0;
}

.wheel-settings__builtin {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-1);
  padding: var(--space-2);
  border: 1px solid var(--color-border-strong);
  border-radius: var(--radius-md);
  background: var(--color-surface-2);
  cursor: pointer;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
}

.wheel-settings__builtin--on {
  border: 2px solid var(--color-accent);
  background: var(--color-accent-soft);
}

.wheel-settings__builtin:focus-within {
  outline: 2px solid var(--focus-ring-color);
  outline-offset: 2px;
}

.wheel-settings__thumb {
  width: 40px;
  height: 40px;
}

.wheel-settings__preview {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.wheel-settings__hub {
  flex: 0 0 72px;
  height: 72px;
  border: 4px solid var(--color-border);
  border-radius: 50%;
  background: var(--color-surface);
}
</style>
