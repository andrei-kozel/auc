import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RoleModerator, RoleStreamer } from '@/shared/api/contract'
import { useAuctionStore } from './store'

/**
 * Who is on the board's team (M4-07): the streamer and the active moderators from `state.team`,
 * kept current by `team` messages. `shown` once the streamer has a moderator.
 */
export function useTeamMembers() {
  const { t } = useI18n()
  const store = useAuctionStore()
  const members = computed(() => {
    const named = store.team.map((m) => ({ ...m, name: m.name || t('badges.someone') }))
    // The streamer first, then the moderators in the server's order.
    return [
      ...named.filter((m) => m.role === RoleStreamer),
      ...named.filter((m) => m.role !== RoleStreamer),
    ]
  })
  const shown = computed(() => members.value.some((m) => m.role === RoleModerator))
  return { members, shown }
}
