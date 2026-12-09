/**
 * The streamer's moderators and their invite links (M4-01). Loaded on demand by Settings.
 * An invite's URL carries its token and is shown once: `create` hands it to the caller and the
 * store keeps only the invite row.
 */
import { defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'
import type { Invite, InviteCreated, Moderator } from '@/shared/api/contract'
import * as moderatorsApi from './api'
import type { InvitePreset } from './presets'

export type LoadStatus = 'idle' | 'loading' | 'ready' | 'error'

export const useModeratorsStore = defineStore('moderators', () => {
  const status = ref<LoadStatus>('idle')
  const items = shallowRef<Moderator[]>([])
  const invites = shallowRef<Invite[]>([])
  /** Active moderators allowed; 0 = unlimited. */
  const limit = ref(0)

  const openInvites = computed(() => invites.value.filter((invite) => invite.state === 'open'))

  async function fetchList(): Promise<void> {
    if (status.value !== 'ready') status.value = 'loading'
    try {
      const result = await moderatorsApi.listModerators()
      items.value = result.items ?? []
      invites.value = result.invites ?? []
      limit.value = result.limit
      status.value = 'ready'
    } catch (error) {
      if (status.value !== 'ready') status.value = 'error'
      throw error
    }
  }

  let running: Promise<void> | null = null
  let queued: Promise<void> | null = null

  /**
   * Fetches the list. A call while a fetch runs queues one more after it (one at most), since
   * the running answer may predate the change that prompted the call (a `moderators` message):
   * answers never apply out of order, and the caller's promise settles with the fresh list.
   */
  function load(): Promise<void> {
    if (!running) {
      running = fetchList().finally(() => {
        running = null
      })
      return running
    }
    queued ??= running
      .catch(() => {})
      .then(() => {
        queued = null
        return load()
      })
    return queued
  }

  /** A named preset grants its own set, so no permissions are sent. */
  async function create(preset: InvitePreset): Promise<InviteCreated> {
    const created = await moderatorsApi.createInvite({ preset, permissions: [] })
    invites.value = [created.invite, ...invites.value]
    return created
  }

  async function revoke(id: string): Promise<void> {
    await moderatorsApi.revokeInvite(id)
    invites.value = invites.value.map((invite) =>
      invite.id === id ? { ...invite, state: 'revoked' } : invite,
    )
  }

  /** Replaces the row with the server's answer; a failure leaves the list as it was. */
  async function update(
    id: string,
    version: number,
    preset: string,
    permissions: string[],
  ): Promise<Moderator> {
    const updated = await moderatorsApi.updateModerator(id, { version, preset, permissions })
    items.value = items.value.map((item) => (item.id === id ? updated : item))
    return updated
  }

  async function remove(id: string): Promise<void> {
    await moderatorsApi.removeModerator(id)
    items.value = items.value.filter((item) => item.id !== id)
  }

  return { status, items, invites, limit, openInvites, load, create, revoke, update, remove }
})
