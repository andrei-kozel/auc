<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AAvatar, ABadge, AButton } from '@/shared/ui'
import { RoleStreamer, type TeamMember } from '@/shared/api/contract'
import * as perm from '@/shared/api/generated/commands'

/**
 * The Team tab of the phone layout (M4-08, m4-design §8): who is on the team, what this user
 * may do, and Leave (PD-23).
 */
const props = defineProps<{
  team: TeamMember[]
  /** The signed-in user, marked "(you)". */
  userId: string | undefined
  /** This user's role on the team: a preset name (helper, moderator, cohost, custom). */
  preset: string | undefined
  permissions: readonly string[]
  leaving?: boolean
}>()
const emit = defineEmits<{ leave: [] }>()

const { t, te } = useI18n()

/** The permissions shown, in SPEC's table order; Review AI gates nothing yet (M6). */
const shownPermissions: perm.PermissionName[] = [
  perm.PermissionNamePlaceBids,
  perm.PermissionNameEditLots,
  perm.PermissionNameGroupLots,
  perm.PermissionNameSplit,
  perm.PermissionNameDelete,
  perm.PermissionNameChangeAmounts,
  perm.PermissionNameTimer,
  perm.PermissionNamePickWinner,
  perm.PermissionNameRefunds,
  perm.PermissionNameViewAmounts,
  perm.PermissionNameUndoOthers,
  perm.PermissionNameEditSettings,
  perm.PermissionNameRollback,
]
const granted = computed(() => shownPermissions.filter((p) => props.permissions.includes(p)))
const presetLabel = computed(() =>
  props.preset && te(`moderators.presets.${props.preset}`)
    ? t(`moderators.presets.${props.preset}`)
    : '',
)
</script>

<template>
  <div class="team" data-test="team-panel">
    <section aria-labelledby="team-members">
      <h3 id="team-members" class="team__h3">{{ t('moderating.team.title') }}</h3>
      <ul class="team__list">
        <li v-for="member in team" :key="member.userId" class="team__member">
          <AAvatar :name="member.name || '?'" size="sm" tone="soft" decorative />
          <span class="team__name" data-testid="truncation-check">
            {{ member.name || t('log.deletedUser') }}
            <span v-if="member.userId === userId" class="team__you">{{
              t('moderating.team.you')
            }}</span>
          </span>
          <ABadge :tone="member.role === RoleStreamer ? 'accent' : 'neutral'" size="sm">
            {{
              member.role === RoleStreamer
                ? t('moderating.team.streamer')
                : (member.userId === userId && presetLabel) || t('moderating.team.moderator')
            }}
          </ABadge>
        </li>
      </ul>
    </section>

    <section aria-labelledby="team-mine">
      <h3 id="team-mine" class="team__h3">
        {{ t('moderating.team.yourPermissions') }}
        <ABadge v-if="presetLabel" tone="neutral" size="sm" data-test="team-preset">
          {{ presetLabel }}
        </ABadge>
      </h3>
      <ul v-if="granted.length" class="team__perms" data-test="team-permissions">
        <li v-for="p in granted" :key="p">{{ t(`moderators.permissions.${p}`) }}</li>
      </ul>
      <p v-else class="team__muted">{{ t('moderating.team.nothing') }}</p>
    </section>

    <AButton
      variant="danger"
      icon-start="log-out"
      block
      :loading="leaving"
      data-test="team-leave"
      @click="emit('leave')"
    >
      {{ t('moderating.leave') }}
    </AButton>
  </div>
</template>

<style scoped>
.team {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}

.team__h3 {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-bottom: var(--space-2);
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-medium);
}

.team__list,
.team__perms {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  list-style: none;
}

.team__member {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-height: var(--control-height-md);
}

.team__name {
  flex: 1 1 auto;
  min-width: 0;
  overflow-wrap: anywhere;
}

.team__you,
.team__muted {
  color: var(--color-text-2);
}

.team__perms li {
  padding-inline-start: var(--space-3);
  border-inline-start: 2px solid var(--color-accent);
}
</style>
