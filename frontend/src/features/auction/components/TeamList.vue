<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AAvatar, ABadge } from '@/shared/ui'
import { RoleStreamer, type TeamMember } from '@/shared/api/contract'
import { useAuthStore } from '@/features/auth/store'

/** Everyone on the board's team by name and role: in a popover on a desktop, a sheet on a phone. */
defineProps<{ members: TeamMember[] }>()

const { t } = useI18n()
const auth = useAuthStore()
const selfId = computed(() => auth.me?.user.id)
</script>

<template>
  <ul class="team-list" data-test="board-team-list">
    <li
      v-for="(member, index) in members"
      :key="`${index}:${member.userId}`"
      class="team-list__member"
      data-test="board-team-member"
    >
      <AAvatar
        :name="member.name"
        size="sm"
        :tone="member.role === RoleStreamer ? 'accent' : 'soft'"
        decorative
      />
      <span class="team-list__name">
        {{ member.name }}
        <span v-if="member.userId === selfId" class="team-list__you">{{
          t('topBar.teamYou')
        }}</span>
      </span>
      <ABadge size="sm" :tone="member.role === RoleStreamer ? 'accent' : 'neutral'">
        {{ member.role === RoleStreamer ? t('topBar.roleStreamer') : t('topBar.roleModerator') }}
      </ABadge>
    </li>
  </ul>
</template>

<style scoped>
.team-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  list-style: none;
}

.team-list__member {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}

.team-list__name {
  flex: 1 1 auto;
  min-width: 0;
  overflow-wrap: anywhere;
}

.team-list__you {
  color: var(--color-text-2);
}
</style>
