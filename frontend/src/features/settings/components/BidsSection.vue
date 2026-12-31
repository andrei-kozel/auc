<script setup lang="ts">
import { computed, toRaw, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABanner, ASegmented } from '@/shared/ui'
import {
  AutoAddModes,
  NameFromModes,
  type AutoAdd,
  type BidsSettings,
  type NameFrom,
} from '@/shared/api/contract'
import SettingRow from './SettingRow.vue'

/**
 * Settings → Bids (M3-04, m3-design §8): how channel-point redemptions enter the auction —
 * auto-add (Always / When it matches / Never) and where the lot name comes from. Part of the
 * settings draft like the other server sections.
 */
const model = defineModel<BidsSettings>({ required: true })

const { t } = useI18n()
const uid = useId()

function patch(change: (draft: BidsSettings) => void) {
  const draft = structuredClone(toRaw(model.value)) as BidsSettings
  change(draft)
  model.value = draft
}

const autoAdd = computed<AutoAdd>({
  get: () =>
    (AutoAddModes as readonly string[]).includes(model.value.autoAdd)
      ? (model.value.autoAdd as AutoAdd)
      : 'whenMatches',
  set: (value) => patch((d) => (d.autoAdd = value)),
})
const autoAddOptions = computed(() =>
  AutoAddModes.map((value) => ({
    value,
    label: t(`bidsSettings.${value}`),
    hint: t(`bidsSettings.${value}Hint`),
  })),
)

const nameFrom = computed<NameFrom>({
  get: () =>
    (NameFromModes as readonly string[]).includes(model.value.nameFrom)
      ? (model.value.nameFrom as NameFrom)
      : 'message',
  set: (value) => patch((d) => (d.nameFrom = value)),
})
const nameFromOptions = computed(() => [
  { value: 'message' as const, label: t('bidsSettings.nameMessage') },
  { value: 'username' as const, label: t('bidsSettings.nameUsername') },
])
</script>

<template>
  <div class="bids-section">
    <!-- Not a fieldset: browsers place a legend each in its own way (PG-19). -->
    <div
      class="bids-section__group"
      role="radiogroup"
      :aria-labelledby="`${uid}-title`"
      :aria-describedby="`${uid}-hint`"
      data-test="bids-auto-add"
    >
      <h3 :id="`${uid}-title`" class="bids-section__title">{{ t('bidsSettings.autoAdd') }}</h3>
      <p :id="`${uid}-hint`" class="bids-section__hint">{{ t('bidsSettings.autoAddHint') }}</p>
      <div class="bids-section__options">
        <label
          v-for="option in autoAddOptions"
          :key="option.value"
          class="bids-section__option"
          :class="{ 'bids-section__option--on': autoAdd === option.value }"
          :data-test="`bids-auto-add-${option.value}`"
        >
          <input
            v-model="autoAdd"
            class="bids-section__radio"
            type="radio"
            :name="`${uid}-auto-add`"
            :value="option.value"
            :aria-describedby="`${uid}-${option.value}`"
          />
          <span class="bids-section__option-text">
            <span class="bids-section__option-title">{{ option.label }}</span>
            <span :id="`${uid}-${option.value}`" class="bids-section__option-hint">{{
              option.hint
            }}</span>
          </span>
        </label>
      </div>
    </div>

    <SettingRow :title="t('bidsSettings.nameFrom')" :description="t('bidsSettings.nameFromHint')">
      <ASegmented
        v-model="nameFrom"
        :options="nameFromOptions"
        :label="t('bidsSettings.nameFrom')"
        size="sm"
        block
        data-test="bids-name-from"
      />
    </SettingRow>

    <ABanner tone="info" compact data-test="bids-no-auction-note">
      {{ t('bidsSettings.noAuctionNote') }}
    </ABanner>
  </div>
</template>

<style scoped>
.bids-section {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.bids-section__group {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding-top: var(--space-4);
  border-top: var(--border-width) solid var(--color-border);
}

.bids-section__title {
  font-size: var(--font-size-base);
  font-weight: var(--font-weight-medium);
}

.bids-section__hint {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.bids-section__options {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
  gap: var(--space-2);
}

.bids-section__option {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-3-5);
  border: var(--border-width-strong) solid var(--color-border);
  border-radius: var(--radius-md);
  cursor: pointer;
}

.bids-section__option--on {
  border-color: var(--color-accent);
  background: var(--color-accent-soft);
}

.bids-section__radio {
  flex: none;
  margin-top: var(--space-0-5);
}

.bids-section__option-text {
  display: flex;
  flex-direction: column;
  gap: var(--space-0-5);
}

.bids-section__option-title {
  font-weight: var(--font-weight-medium);
}

.bids-section__option-hint {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}
</style>
