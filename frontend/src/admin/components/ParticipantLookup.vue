<script setup lang="ts">
import { ref } from 'vue'

import type { AdminParticipant, AdminParticipants } from '@/shared/api/generated/dto'
import { ABanner, AButton, AInput, ATable, ATd, ATh, ATr } from '@/shared/ui'

import { adminApi, query } from '../api'
import { dateTime, errorText } from '../format'

/**
 * Participant lookup (GET /admin/api/participants, audited): by streamer handle and exact
 * nickname, or by Twitch user id. Emits the participant the admin chooses.
 */
const props = withDefaults(defineProps<{ handle?: string; chooseLabel?: string }>(), {
  handle: '',
  chooseLabel: 'Choose',
})
const emit = defineEmits<{ choose: [participant: AdminParticipant] }>()

const handle = ref(props.handle)
const nickname = ref('')
const twitchId = ref('')
const items = ref<AdminParticipant[]>()
const error = ref('')
const busy = ref(false)

async function search() {
  error.value = ''
  const params = twitchId.value.trim()
    ? { twitchId: twitchId.value.trim() }
    : { handle: handle.value.trim(), nickname: nickname.value.trim() }
  busy.value = true
  try {
    items.value = (await adminApi.get<AdminParticipants>('/participants' + query(params))).items
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="lookup">
    <form class="lookup__form" @submit.prevent="search">
      <AInput v-model="handle" label="Streamer handle" size="sm" />
      <AInput v-model="nickname" label="Nickname (exact)" size="sm" />
      <AInput v-model="twitchId" label="or Twitch user id" size="sm" />
      <AButton type="submit" size="sm" :loading="busy">Find</AButton>
    </form>
    <ABanner v-if="error" tone="danger" compact>{{ error }}</ABanner>
    <ATable v-if="items" caption="Participants" hide-caption density="compact">
      <thead>
        <ATr>
          <ATh>Streamer</ATh>
          <ATh>Source</ATh>
          <ATh>Nickname</ATh>
          <ATh align="end">Bids</ATh>
          <ATh>Last bid</ATh>
          <ATh />
        </ATr>
      </thead>
      <tbody>
        <ATr v-for="p in items" :key="p.participantId">
          <ATd>@{{ p.handle }}</ATd>
          <ATd>{{ p.source }}</ATd>
          <ATd>{{ p.erased ? 'Anonymous (erased)' : p.nickname }}</ATd>
          <ATd numeric>{{ p.bids }}</ATd>
          <ATd muted>{{ dateTime(p.lastAt) }}</ATd>
          <ATd align="end">
            <AButton size="sm" variant="secondary" @click="emit('choose', p)">
              {{ chooseLabel }}
            </AButton>
          </ATd>
        </ATr>
        <ATr v-if="items.length === 0">
          <ATd muted :colspan="6">No participant found.</ATd>
        </ATr>
      </tbody>
    </ATable>
  </div>
</template>

<style scoped>
.lookup {
  display: grid;
  gap: var(--space-3);
}
.lookup__form {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  align-items: end;
}
</style>
