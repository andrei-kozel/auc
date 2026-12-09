<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AAvatar, AAvatarGroup, ABadge, APopover } from '@/shared/ui'
import { RoleModerator, RoleStreamer } from '@/shared/api/contract'
import { useAuthStore } from '@/features/auth/store'
import { useAuctionStore } from '../store'

/**
 * Who is on the board's team (M4-07, design prompt: "streamer + moderator avatars" in the top
 * bar): the streamer and the active moderators from `state.team`, kept current by `team`
 * messages. Shown once the streamer has a moderator; a list in a popover names everyone.
 */
const { t } = useI18n()
const store = useAuctionStore()
const auth = useAuthStore()

const open = ref(false)
const selfId = computed(() => auth.me?.user.id)

const members = computed(() => {
  const team = store.team
  const named = team.map((m) => ({ ...m, name: m.name || t('badges.someone') }))
  // The streamer first, then the moderators in the server's order.
  return [
    ...named.filter((m) => m.role === RoleStreamer),
    ...named.filter((m) => m.role !== RoleStreamer),
  ]
})
const visible = computed(() => members.value.some((m) => m.role === RoleModerator))
watch(visible, (shown) => {
  if (!shown) open.value = false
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
    v-if="visible"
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
        data-test="board-team"
        @click="toggle"
      >
        <AAvatarGroup :items="avatars" :label="label" :max="3" size="sm" aria-hidden="true" />
      </button>
    </template>
    <template #default>
      <p class="board-team__title">{{ t('topBar.team') }}</p>
      <ul class="board-team__list" data-test="board-team-list">
        <li
          v-for="(member, index) in members"
          :key="`${index}:${member.userId}`"
          class="board-team__member"
          data-test="board-team-member"
        >
          <AAvatar
            :name="member.name"
            size="sm"
            :tone="member.role === RoleStreamer ? 'accent' : 'soft'"
            decorative
          />
          <span class="board-team__name">
            {{ member.name }}
            <span v-if="member.userId === selfId" class="board-team__you">{{
              t('topBar.teamYou')
            }}</span>
          </span>
          <ABadge size="sm" :tone="member.role === RoleStreamer ? 'accent' : 'neutral'">
            {{
              member.role === RoleStreamer ? t('topBar.roleStreamer') : t('topBar.roleModerator')
            }}
          </ABadge>
        </li>
      </ul>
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

.board-team__title {
  margin-bottom: var(--space-2);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
}

.board-team__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  list-style: none;
}

.board-team__member {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}

.board-team__name {
  flex: 1 1 auto;
  min-width: 0;
  overflow-wrap: anywhere;
}

.board-team__you {
  color: var(--color-text-2);
}
</style>
