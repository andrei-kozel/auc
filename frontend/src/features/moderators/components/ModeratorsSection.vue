<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AAvatar,
  ABadge,
  ABanner,
  AButton,
  AButtonRow,
  AModal,
  ASkeleton,
  useToast,
} from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import type { Moderator } from '@/shared/api/contract'
import { onModeratorsChanged, onRealtimeOpen } from '@/shared/api/ws'
import { moderatorImportUrl } from '../api'
import { invitePresets, presetPermissions } from '../presets'
import { useModeratorsStore } from '../store'
import InviteDialog from './InviteDialog.vue'
import PermissionEditor from './PermissionEditor.vue'

/**
 * Settings → Moderators (M4-01): current moderators (edit permissions, remove) and the single-use
 * invite links. It owns its store and loading state, independent of the settings draft.
 */
const { t, te } = useI18n()
const fmt = useFormat()
const toast = useToast()
const store = useModeratorsStore()
const dialogOpen = ref(false)
const importUrl = moderatorImportUrl()

function reload() {
  void store.load().catch(() => {})
}

/**
 * The clock of the "expires in …" texts. An invite that expires while the page is open leaves
 * the list by it: the server sends no message for that.
 */
const now = ref(Date.now())
let clock: ReturnType<typeof setInterval> | undefined
const openInvites = computed(() =>
  store.openInvites.filter((invite) => Date.parse(invite.expiresAt) > now.value),
)

function presetLabel(preset: string): string {
  return te(`moderators.presets.${preset}`) ? t(`moderators.presets.${preset}`) : preset
}

/** "Co-host (changed)" when the permissions differ from the picked preset's (m4-design §3.2). */
function moderatorPresetLabel(item: Moderator): string {
  const named = invitePresets.find((name) => name === item.preset)
  const set = named ? presetPermissions[named] : undefined
  const differs =
    set !== undefined &&
    (set.length !== item.permissions.length || set.some((p) => !item.permissions.includes(p)))
  return differs
    ? `${presetLabel(item.preset)} ${t('moderators.editor.changed')}`
    : presetLabel(item.preset)
}

/** The moderator whose editor is open; null while it is closed. */
const editing = ref<Moderator | null>(null)
/** The dialog's own bottom row: the editor puts its buttons there. */
const editorActions = ref<HTMLElement | null>(null)
const editOpen = computed({
  get: () => editing.value !== null,
  set: (isOpen: boolean) => {
    if (!isOpen) editing.value = null
  },
})

function saved() {
  editing.value = null
  toast.show({ message: t('moderators.editor.saved'), tone: 'success' })
}

/** The moderator the remove dialog asks about; null while it is closed. */
const removing = ref<Moderator | null>(null)
const removeBusy = ref(false)
const removeOpen = computed({
  get: () => removing.value !== null,
  set: (isOpen: boolean) => {
    if (!isOpen) removing.value = null
  },
})

async function remove() {
  const moderator = removing.value
  if (moderator === null || removeBusy.value) return
  removeBusy.value = true
  try {
    await store.remove(moderator.id)
    removing.value = null
    toast.show({ message: t('moderators.removed'), tone: 'success' })
  } catch {
    toast.show({ message: t('moderators.removeFailed'), tone: 'danger' })
  } finally {
    removeBusy.value = false
  }
}

/** The invite the confirm dialog asks about; null while it is closed. */
const revoking = ref<string | null>(null)
const revokeBusy = ref(false)
const revokeOpen = computed({
  get: () => revoking.value !== null,
  set: (isOpen: boolean) => {
    if (!isOpen) revoking.value = null
  },
})

async function revoke() {
  const id = revoking.value
  if (id === null || revokeBusy.value) return
  revokeBusy.value = true
  try {
    await store.revoke(id)
    revoking.value = null
    toast.show({ message: t('moderators.revoked'), tone: 'success' })
  } catch {
    toast.show({ message: t('moderators.revokeFailed'), tone: 'danger' })
  } finally {
    revokeBusy.value = false
  }
}
/**
 * The list changed elsewhere (a `moderators` message: an invite accepted, a moderator left, an
 * import activated, another tab), or a reconnect may have missed such a message: refetch
 * quietly. Settings holds the socket open. A failure keeps the list shown.
 */
function refresh() {
  if (store.status !== 'ready') return reload()
  void store.load().then(dropGone, () => {})
}

/**
 * A dialog about a row that is gone after a refresh closes. An open editor keeps its draft: a
 * changed grant answers its save with a conflict, which reloads it (PermissionEditor).
 */
function dropGone() {
  const has = (id: string) => store.items.some((item) => item.id === id)
  if (editing.value && !has(editing.value.id)) {
    editing.value = null
    toast.show({ message: t('moderators.gone'), tone: 'neutral' })
  }
  if (removing.value && !removeBusy.value && !has(removing.value.id)) removing.value = null
  const revokeId = revoking.value
  if (revokeId !== null && !revokeBusy.value && !store.openInvites.some((i) => i.id === revokeId))
    revoking.value = null
}

let stopMessages: (() => void) | undefined
let stopOpen: (() => void) | undefined

onMounted(() => {
  reload()
  clock = setInterval(() => {
    now.value = Date.now()
  }, 15_000)
  stopMessages = onModeratorsChanged(refresh)
  stopOpen = onRealtimeOpen(refresh)
})

onBeforeUnmount(() => {
  clearInterval(clock)
  stopMessages?.()
  stopOpen?.()
})
</script>

<template>
  <section id="moderators" class="settings__card" aria-labelledby="settings-moderators">
    <h2 id="settings-moderators" class="moderators__h2">{{ t('moderators.title') }}</h2>
    <p class="moderators__lead">{{ t('moderators.lead') }}</p>

    <ABanner v-if="store.status === 'error'" tone="danger">
      {{ t('moderators.loadFailed') }}
      <template #actions>
        <AButton variant="secondary" size="sm" data-test="moderators-retry" @click="reload">{{
          t('common.retry')
        }}</AButton>
      </template>
    </ABanner>

    <div
      v-else-if="store.status === 'idle' || store.status === 'loading'"
      class="moderators__loading"
      aria-busy="true"
      role="status"
      :aria-label="t('moderators.loading')"
    >
      <ASkeleton v-for="n in 2" :key="n" shape="block" height="44px" />
    </div>

    <template v-else>
      <ul
        v-if="store.items.length"
        class="moderators__list"
        :aria-label="t('moderators.listLabel')"
      >
        <li
          v-for="item in store.items"
          :key="item.id"
          class="moderators__row"
          data-test="moderator-row"
        >
          <AAvatar :name="item.name" size="sm" decorative />
          <span class="moderators__name">{{ item.name }}</span>
          <ABadge size="sm" variant="surface">{{ moderatorPresetLabel(item) }}</ABadge>
          <span class="moderators__status a-text-small">
            <ABadge v-if="item.blocked === 'limit'" size="sm" tone="warning">{{
              t('moderators.planLimit')
            }}</ABadge>
            <template v-else-if="item.status === 'pending'">
              {{
                item.expiresAt
                  ? t('moderators.waitingUntil', { when: fmt.relative(item.expiresAt, now) })
                  : t('moderators.waitingForLogin')
              }}
            </template>
            <ABadge v-else size="sm" tone="success">{{ t('moderators.statusActive') }}</ABadge>
          </span>
          <span class="moderators__row-actions">
            <AButton variant="ghost" size="sm" data-test="moderator-edit" @click="editing = item">
              {{ t('moderators.edit') }}
            </AButton>
            <AButton
              variant="ghost"
              size="sm"
              data-test="moderator-remove"
              @click="removing = item"
            >
              {{ t('moderators.remove') }}
            </AButton>
          </span>
        </li>
      </ul>
      <p v-else class="moderators__empty">{{ t('moderators.empty') }}</p>

      <h3 class="moderators__h3">{{ t('moderators.invitesTitle') }}</h3>
      <ul v-if="openInvites.length" class="moderators__list">
        <li
          v-for="invite in openInvites"
          :key="invite.id"
          class="moderators__row"
          data-test="invite-row"
        >
          <span class="moderators__name">{{ presetLabel(invite.preset) }}</span>
          <span class="moderators__status a-text-small">{{
            t('moderators.expires', { when: fmt.relative(invite.expiresAt, now) })
          }}</span>
          <AButton
            variant="ghost"
            size="sm"
            data-test="invite-revoke"
            @click="revoking = invite.id"
          >
            {{ t('moderators.revoke') }}
          </AButton>
        </li>
      </ul>
      <p v-else class="moderators__empty">{{ t('moderators.noInvites') }}</p>

      <div class="moderators__actions">
        <AButtonRow stack>
          <AButton data-test="invite-open" @click="dialogOpen = true">{{
            t('moderators.invite')
          }}</AButton>
          <AButton variant="secondary" :href="importUrl" data-test="import-open">{{
            t('moderators.import.button')
          }}</AButton>
        </AButtonRow>
        <p class="moderators__note a-text-small" data-test="import-note">
          {{ t('moderators.import.note', { preset: t('moderators.presets.helper') }) }}
        </p>
      </div>
    </template>

    <InviteDialog v-model:open="dialogOpen" />

    <AModal
      v-model:open="editOpen"
      :title="t('moderators.editor.title', { name: editing?.name ?? '' })"
      :close-label="t('moderators.dialog.close')"
    >
      <PermissionEditor
        v-if="editing"
        :key="editing.id"
        :moderator="editing"
        :actions="editorActions"
        @saved="saved"
        @cancel="editing = null"
      />
      <template #footer><div ref="editorActions" class="moderators__editor-actions" /></template>
    </AModal>

    <AModal
      v-model:open="removeOpen"
      :title="t('moderators.removeTitle', { name: removing?.name ?? '' })"
      :close-label="t('moderators.dialog.close')"
      :persistent="removeBusy"
      size="sm"
    >
      <div class="moderators__confirm" data-test="remove-dialog">
        <p>{{ t('moderators.removeDescription') }}</p>
        <AButtonRow stack align="end">
          <AButton
            variant="ghost"
            :disabled="removeBusy"
            data-test="remove-cancel"
            @click="removeOpen = false"
          >
            {{ t('moderators.cancel') }}
          </AButton>
          <AButton
            variant="danger-solid"
            :loading="removeBusy"
            data-test="remove-confirm"
            @click="remove"
          >
            {{ t('moderators.removeConfirm') }}
          </AButton>
        </AButtonRow>
      </div>
    </AModal>

    <AModal
      v-model:open="revokeOpen"
      :title="t('moderators.revokeTitle')"
      :close-label="t('moderators.dialog.close')"
      :persistent="revokeBusy"
      size="sm"
    >
      <div class="moderators__confirm" data-test="revoke-dialog">
        <p>{{ t('moderators.revokeDescription') }}</p>
        <AButtonRow stack align="end">
          <AButton
            variant="ghost"
            :disabled="revokeBusy"
            data-test="revoke-cancel"
            @click="revokeOpen = false"
          >
            {{ t('moderators.cancel') }}
          </AButton>
          <AButton
            variant="danger-solid"
            :loading="revokeBusy"
            data-test="revoke-confirm"
            @click="revoke"
          >
            {{ t('moderators.revokeConfirm') }}
          </AButton>
        </AButtonRow>
      </div>
    </AModal>
  </section>
</template>

<style scoped>
.moderators__editor-actions {
  flex: 1 1 100%;
  min-width: 0;
}

.moderators__h2 {
  padding-bottom: var(--space-3);
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-medium);
}

.moderators__lead,
.moderators__empty {
  color: var(--color-text-2);
}

.moderators__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.moderators__h3 {
  margin-top: var(--space-5);
  padding-bottom: var(--space-2);
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-medium);
}

.moderators__list {
  display: flex;
  flex-direction: column;
  padding: 0;
  list-style: none;
}

.moderators__row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-3);
  padding: var(--space-3) 0;
  border-top: var(--border-width) solid var(--color-border);
}

.moderators__name {
  flex: 1 1 140px;
  min-width: 0;
  overflow-wrap: anywhere;
  font-weight: var(--font-weight-medium);
}

.moderators__status {
  color: var(--color-text-2);
}

.moderators__row-actions {
  display: flex;
  gap: var(--space-1);
}

.moderators__actions {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  margin-top: var(--space-4);
}

.moderators__note {
  margin: 0;
  color: var(--color-text-muted);
}

.moderators__confirm {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}
</style>
