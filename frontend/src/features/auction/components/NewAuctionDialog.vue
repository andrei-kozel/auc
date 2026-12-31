<script setup lang="ts">
import { computed, ref, watch, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { ABanner, AButton, AButtonRow, AInput, AModal, ASelect } from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useFormat } from '@/shared/i18n/format'
import {
  BuiltinAuctionTypes,
  CodeHandleRequired,
  CodeLiveAuctionExists,
  MaxAuctionNameLength,
  type CustomAuctionType,
} from '@/shared/api/contract'
import { useAuctionStore } from '../store'
import { customPrefix } from '../auctionTypes'

/** Names and creates an auction (M1-01, M1-09). One live auction at a time (M1-12). */
const props = withDefaults(defineProps<{ customTypes?: CustomAuctionType[] }>(), {
  customTypes: () => [],
})
const open = defineModel<boolean>('open', { default: false })
const emit = defineEmits<{ created: [] }>()

const { t } = useI18n()
const formId = useId()
const fmt = useFormat()
const store = useAuctionStore()
const router = useRouter()

const name = ref('')
const type = ref<string>('games')
const submitted = ref(false)
const busy = ref(false)
const failure = ref<'liveExists' | 'handleRequired' | 'other' | null>(null)
const otherMessage = ref('')

const typeOptions = computed(() => [
  ...BuiltinAuctionTypes.map((value) => ({
    value: value as string,
    label: t(`auctionTypes.${value}`),
  })),
  ...props.customTypes.map((custom) => ({
    value: `${customPrefix}${custom.id}`,
    label: custom.name,
  })),
])

const nameError = computed(() => {
  if (!submitted.value) return undefined
  const trimmed = name.value.trim()
  if (!trimmed) return t('newAuction.nameRequired')
  if ([...trimmed].length > MaxAuctionNameLength)
    return t('newAuction.nameTooLong', { max: MaxAuctionNameLength })
  return undefined
})

watch(open, (isOpen) => {
  if (!isOpen) return
  name.value = t('newAuction.defaultName', { date: fmt.date(Date.now()) })
  type.value = 'games'
  submitted.value = false
  failure.value = null
})

async function submit() {
  submitted.value = true
  if (nameError.value) return
  busy.value = true
  failure.value = null
  try {
    await store.create({ name: name.value.trim(), type: type.value })
    open.value = false
    emit('created')
  } catch (error) {
    if (isApiError(error, CodeLiveAuctionExists)) {
      failure.value = 'liveExists'
      // Another tab created it: show it here too (QA BUG-07), behind the dialog.
      void store.load().catch(() => {})
    } else if (isApiError(error, CodeHandleRequired)) failure.value = 'handleRequired'
    else {
      failure.value = 'other'
      otherMessage.value = `${t('newAuction.failed')} ${apiErrorMessage(error, t)}`
    }
  } finally {
    busy.value = false
  }
}

async function openLive() {
  open.value = false
  await router.push('/')
  // A failed load shows its own error state on the board.
  await store.load().catch(() => {})
}

async function pickHandle() {
  open.value = false
  await router.push('/onboarding/handle')
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('newAuction.title')"
    :description="t('newAuction.description')"
    :close-label="t('newAuction.close')"
    icon="gavel"
    :persistent="busy"
    initial-focus="input"
  >
    <form
      :id="formId"
      class="new-auction"
      novalidate
      data-test="new-auction-form"
      @submit.prevent="submit"
    >
      <AInput
        v-model="name"
        :label="t('newAuction.name')"
        :error="nameError"
        :maxlength="MaxAuctionNameLength"
        required
        data-test="new-auction-name"
      />
      <ASelect
        v-model="type"
        :label="t('newAuction.type')"
        :options="typeOptions"
        data-test="new-auction-type"
      />

      <ABanner
        v-if="failure === 'liveExists'"
        tone="warning"
        compact
        data-test="new-auction-live-exists"
      >
        {{ t('newAuction.liveExists') }}
        <template #actions>
          <AButton variant="secondary" size="sm" @click="openLive">{{
            t('newAuction.openLive')
          }}</AButton>
        </template>
      </ABanner>
      <ABanner v-else-if="failure === 'handleRequired'" tone="warning" compact>
        {{ t('newAuction.handleRequired') }}
        <template #actions>
          <AButton variant="secondary" size="sm" @click="pickHandle">{{
            t('newAuction.pickHandle')
          }}</AButton>
        </template>
      </ABanner>
      <ABanner v-else-if="failure === 'other'" tone="danger" compact>{{ otherMessage }}</ABanner>
    </form>

    <template #footer>
      <AButtonRow stack align="end">
        <AButton variant="ghost" :disabled="busy" @click="open = false">{{
          t('newAuction.cancel')
        }}</AButton>
        <AButton type="submit" :form="formId" :loading="busy" data-test="new-auction-submit">{{
          t('newAuction.create')
        }}</AButton>
      </AButtonRow>
    </template>
  </AModal>
</template>

<style scoped>
.new-auction {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}
</style>
