<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AChip, AIconButton, AInput } from '@/shared/ui'
import {
  BuiltinAuctionTypes,
  MaxCustomTypes,
  MaxTypeLabelLength,
  type CustomAuctionType,
} from '@/shared/api/contract'
import { customTypeId } from '../customTypes'

/** Custom auction types (M1-09): add, rename, delete. Part of the settings draft. */
const types = defineModel<CustomAuctionType[]>({ required: true })
const emit = defineEmits<{ valid: [ok: boolean] }>()

const { t } = useI18n()
const name = ref('')
const tried = ref(false)

/** As the server stores names: trimmed, inner whitespace runs collapsed to one space. */
const clean = (value: string) => value.trim().replace(/\s+/gu, ' ')
const lower = (value: string) => clean(value).toLocaleLowerCase()

function nameError(value: string, ignoreIndex = -1): string | undefined {
  const trimmed = clean(value)
  if (!trimmed) return t('auctionTypesSettings.nameRequired')
  if ([...trimmed].length > MaxTypeLabelLength)
    return t('auctionTypesSettings.nameTooLong', { max: MaxTypeLabelLength })
  if (types.value.some((type, i) => i !== ignoreIndex && lower(type.name) === lower(trimmed)))
    return t('auctionTypesSettings.duplicate')
  return undefined
}

const rowErrors = computed(() => types.value.map((type, i) => nameError(type.name, i)))
const addError = computed(() => {
  if (types.value.length >= MaxCustomTypes)
    return t('auctionTypesSettings.max', { max: MaxCustomTypes })
  return tried.value ? nameError(name.value) : undefined
})

function report() {
  emit(
    'valid',
    rowErrors.value.every((e) => !e),
  )
}

function add() {
  tried.value = true
  if (types.value.length >= MaxCustomTypes || nameError(name.value)) return
  const trimmed = clean(name.value)
  types.value = [...types.value, { id: customTypeId(trimmed, types.value), name: trimmed }]
  name.value = ''
  tried.value = false
  report()
}

function rename(index: number, value: string | number) {
  types.value = types.value.map((type, i) =>
    i === index ? { ...type, name: String(value) } : type,
  )
  report()
}

function remove(index: number) {
  types.value = types.value.filter((_, i) => i !== index)
  report()
}
</script>

<template>
  <div class="types">
    <p class="types__lead">{{ t('auctionTypesSettings.lead') }}</p>
    <div>
      <p class="a-text-label">{{ t('auctionTypesSettings.builtins') }}</p>
      <div class="types__chips">
        <AChip v-for="type in BuiltinAuctionTypes" :key="type" :type="type">{{
          t(`auctionTypes.${type}`)
        }}</AChip>
      </div>
    </div>
    <div>
      <p class="a-text-label">{{ t('auctionTypesSettings.custom') }}</p>
      <p v-if="types.length === 0" class="types__none">{{ t('auctionTypesSettings.none') }}</p>
      <ul v-else class="types__list">
        <li
          v-for="(type, index) in types"
          :key="type.id"
          class="types__row"
          data-test="custom-type"
        >
          <div class="types__name">
            <AInput
              :model-value="type.name"
              :label="t('auctionTypesSettings.name', { n: index + 1 })"
              hide-label
              :error="rowErrors[index]"
              :maxlength="MaxTypeLabelLength"
              size="sm"
              @update:model-value="(v) => rename(index, v)"
            />
          </div>
          <AIconButton
            icon="trash"
            variant="ghost"
            size="sm"
            :label="t('auctionTypesSettings.remove', { name: type.name })"
            data-test="custom-type-remove"
            @click="remove(index)"
          />
        </li>
      </ul>
    </div>
    <form class="types__add" novalidate data-test="custom-type-add" @submit.prevent="add">
      <div class="types__name">
        <AInput
          v-model="name"
          :label="t('auctionTypesSettings.newName')"
          :error="addError"
          :maxlength="MaxTypeLabelLength"
          :disabled="types.length >= MaxCustomTypes"
          size="sm"
        />
      </div>
      <AButton
        type="submit"
        variant="secondary"
        size="sm"
        icon-start="plus"
        :disabled="types.length >= MaxCustomTypes"
      >
        {{ t('auctionTypesSettings.add') }}
      </AButton>
    </form>
  </div>
</template>

<style scoped>
.types {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding-top: var(--space-2);
}

.types__lead,
.types__none {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.types__chips {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1-5);
  margin-top: var(--space-2);
}

.types__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: var(--space-2) 0 0;
  padding: 0;
  list-style: none;
}

.types__row,
.types__add {
  display: flex;
  align-items: flex-end;
  gap: var(--space-2);
}

.types__name {
  flex: 1 1 auto;
  min-width: 0;
  max-width: 360px;
}

/* The field and its button are two full rows where they do not fit side by side. */
@media (max-width: 379px) {
  .types__add {
    flex-direction: column;
    align-items: stretch;
  }
}
</style>
