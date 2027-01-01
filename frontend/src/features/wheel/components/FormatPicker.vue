<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ASegmented, AStepper } from '@/shared/ui'
import { MaxGameGroup, MaxGameShow, MinGameGroup, MinGameShow } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import type { WheelOptions } from '../wheelOptions'

/**
 * How the wheel is played (M7-01, M7-02): normal, Dropout (new or classic) or Battle Royale, with
 * the lots per duel and how many lots to spin for. In the spin settings, from the wheel page and in
 * Settings → Wheel.
 */
const props = defineProps<{ options: WheelOptions; locked?: boolean }>()
const emit = defineEmits<{ change: [patch: Partial<WheelOptions>] }>()

const { t } = useI18n()
const fmt = useFormat()

type Family = 'normal' | 'dropout' | 'battle'
const family = computed<Family>({
  get: () => (props.options.format === 'dropoutClassic' ? 'dropout' : props.options.format),
  set: (format) => {
    if (format !== family.value) emit('change', { format })
  },
})
const families = computed(() =>
  (['normal', 'dropout', 'battle'] as const).map((value) => ({
    value,
    label: t(`wheelGame.format.${value === 'battle' ? 'battleShort' : value}`),
    disabled: props.locked,
  })),
)
const variant = computed({
  get: () => props.options.format as 'dropout' | 'dropoutClassic',
  set: (format) => emit('change', { format }),
})
const variants = computed(() => [
  {
    value: 'dropout' as const,
    label: t('wheelGame.format.variantNew'),
    disabled: props.locked,
  },
  {
    value: 'dropoutClassic' as const,
    label: t('wheelGame.format.variantClassic'),
    disabled: props.locked,
  },
])
const group = computed({
  get: () => String(props.options.group),
  set: (value) => emit('change', { group: Number(value) }),
})
const groups = computed(() =>
  Array.from({ length: MaxGameGroup - MinGameGroup + 1 }, (_, i) => ({
    value: String(MinGameGroup + i),
    label: fmt.num(MinGameGroup + i),
    disabled: props.locked,
  })),
)
const show = computed({
  get: () => props.options.show,
  set: (value) => emit('change', { show: value }),
})
</script>

<template>
  <div class="format">
    <div class="format__row">
      <ASegmented
        v-model="family"
        :options="families"
        :label="t('wheelGame.format.label')"
        size="sm"
        class="format__families"
        data-test="game-format"
      />
      <ASegmented
        v-if="family === 'dropout'"
        v-model="variant"
        :options="variants"
        :label="t('wheelGame.format.variantLabel')"
        size="sm"
        data-test="game-variant"
      />
      <div v-if="family === 'battle'" class="format__field">
        <span aria-hidden="true">{{ t('wheelGame.groupLabel') }}</span>
        <ASegmented
          v-model="group"
          :options="groups"
          :label="t('wheelGame.groupLabel')"
          size="sm"
          data-test="game-group"
        />
      </div>
      <AStepper
        v-if="family !== 'normal'"
        v-model="show"
        :label="t('wheelGame.showLabel')"
        :decrease-label="t('wheelGame.fewer')"
        :increase-label="t('wheelGame.more')"
        :min="MinGameShow"
        :max="MaxGameShow"
        :format="fmt.num"
        :disabled="locked"
        data-test="game-show"
      />
    </div>
    <p class="format__hint" data-test="game-hint">
      {{ t(`wheelGame.hint.${options.format}`) }}
      <template v-if="family !== 'normal'">{{ t('wheelGame.showHint') }}</template>
    </p>
  </div>
</template>

<style scoped>
.format {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
}

.format__row,
.format__field {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-4);
}

.format__field {
  column-gap: var(--space-2);
}

.format__field,
.format__hint {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.format__hint {
  max-width: 75ch;
}

.format__families {
  max-width: 100%;
}

/* Phones: one control per line, each as wide as the settings around it. */
@media (max-width: 640px) {
  .format__row {
    flex-direction: column;
    align-items: stretch;
    gap: var(--space-3);
  }

  .format__field {
    flex-direction: column;
    align-items: stretch;
    gap: var(--space-1-5);
    color: var(--color-text);
    font-weight: var(--font-weight-medium);
  }

  .format__families {
    width: 100%;
  }

  /* Three names in one row: each takes the room it needs. */
  .format__families :deep(button) {
    flex: 1 1 auto;
    padding-inline: var(--space-1-5);
  }
}
</style>
