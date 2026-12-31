<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AAvatarGroup, APopover } from '@/shared/ui'
import { RoleStreamer } from '@/shared/api/contract'
import { useTeamMembers } from '../useTeamMembers'
import TeamList from './TeamList.vue'

/**
 * Who is on the board's team (M4-07, design prompt: "streamer + moderator avatars" in the top
 * bar). Shown once the streamer has a moderator; a list in a popover names everyone.
 */
const { t } = useI18n()
const { members, shown } = useTeamMembers()

const open = ref(false)
watch(shown, (on) => {
  if (!on) open.value = false
})
const label = computed(() =>
  t('topBar.teamLabel', { n: members.value.length }, members.value.length),
)
const avatars = computed(() =>
  members.value.map((m) => ({
    name: m.name,
    tone: m.role === RoleStreamer ? ('accent' as const) : ('soft' as const),
  })),
)
</script>

<template>
  <APopover
    v-if="shown"
    v-model:open="open"
    :label="t('topBar.team')"
    placement="bottom-end"
    :width="280"
  >
    <template #trigger="{ toggle, triggerProps }">
      <button
        type="button"
        class="board-team__trigger"
        v-bind="triggerProps"
        :aria-label="label"
        :title="label"
        data-test="board-team"
        @click="toggle"
      >
        <AAvatarGroup :items="avatars" :label="label" :max="3" size="sm" aria-hidden="true" />
      </button>
    </template>
    <template #default>
      <p class="board-team__title">{{ t('topBar.team') }}</p>
      <TeamList :members="members" />
    </template>
  </APopover>
</template>

<style scoped>
.board-team__trigger {
  display: inline-flex;
  padding: var(--space-0-5);
  border: 0;
  border-radius: var(--radius-pill);
  background: transparent;
  color: inherit;
  cursor: pointer;
}

.board-team__trigger:hover {
  background: var(--color-surface-3);
}

.board-team__title {
  margin-bottom: var(--space-2);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
}
</style>
