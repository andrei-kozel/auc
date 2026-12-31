<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ABadge,
  AButton,
  AChip,
  AIconButton,
  AInput,
  APopover,
  ASelect,
  AStatusPill,
} from '@/shared/ui'
import { useRouter } from 'vue-router'
import {
  BuiltinAuctionTypes,
  MaxAuctionNameLength,
  type CustomAuctionType,
} from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { useAuctionStore } from '../store'
import { useCommand } from '../useCommand'
import { useCapabilities } from '../useCapabilities'
import { auctionTypeLabel, chipType, customPrefix } from '../auctionTypes'
import TwitchStatusPill from '@/features/integrations/components/TwitchStatusPill.vue'
import BoardTeam from './BoardTeam.vue'
import TeamChangeAnnouncer from './TeamChangeAnnouncer.vue'

/** Board header (design 1): name, type, status, connection and the auction-level actions. */
const props = withDefaults(
  defineProps<{
    customTypes?: CustomAuctionType[]
    /**
     * Another streamer's auction, opened from the moderator view (M4-08): the user's own Twitch
     * status and the wheel page (which spins the user's own auction) do not belong here.
     */
    moderated?: boolean
  }>(),
  { customTypes: () => [], moderated: false },
)
const emit = defineEmits<{ newAuction: []; endAuction: []; log: [] }>()

const { t } = useI18n()
const fmt = useFormat()
const store = useAuctionStore()
const router = useRouter()
const rename = useCommand()
const caps = useCapabilities()

// What this viewer may do (M4-03). A new auction is the streamer's whatever the grant (§3.3).
const canRename = computed(() => store.isLive && caps.canCommand('auction.rename'))
const canRetype = computed(() => store.isLive && caps.canCommand('auction.setType'))
const canSpin = computed(() => !props.moderated && caps.canCommand('wheel.spin'))
/** The log: a moderator reads the live auction's only (PD-16), the streamer an ended one's too. */
const canReadLog = computed(() => store.isLive || caps.streamer())
const canEnd = computed(() => store.isLive && caps.canCommand('auction.end'))

/** The wheel spins this auction's lots (M2-01); a normal link for new tabs, routed in place. */
function openWheel(event: MouseEvent) {
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return
  event.preventDefault()
  void router.push('/wheel')
}
const retype = useCommand()

const meta = computed(() => store.live?.meta)
const typeText = computed(() => auctionTypeLabel(meta.value?.type, meta.value?.typeLabel, t))

const connection = computed(() => {
  switch (store.connection) {
    case 'open':
      return { status: 'active' as const, text: t('connection.live') }
    case 'connecting':
    case 'idle':
      return { status: 'idle' as const, text: t('connection.connecting') }
    case 'reconnecting':
      return { status: 'reconnecting' as const, text: t('connection.reconnecting') }
    default:
      return { status: 'error' as const, text: t('connection.offline') }
  }
})

// ── rename ──
const editing = ref(false)
const draftName = ref('')
const nameInput = ref<InstanceType<typeof AInput>>()
const renameTrigger = ref<InstanceType<typeof AIconButton>>()

async function startRename() {
  draftName.value = meta.value?.name ?? ''
  editing.value = true
  await nextTick()
  nameInput.value?.focus()
}

/** Leaves the rename form and puts focus back on its pencil button. */
async function stopRename() {
  editing.value = false
  await nextTick()
  ;(renameTrigger.value?.$el as HTMLElement | undefined)?.focus()
}

// The auction ended (here or elsewhere), or the viewer lost editSettings: no more renaming.
watch(canRename, (on) => {
  if (!on) editing.value = false
})

async function saveName() {
  if (rename.busy.value) return
  const name = draftName.value.trim()
  if (!name || name === meta.value?.name) {
    await stopRename()
    return
  }
  const result = await rename.run('auction.rename', { name })
  if (result) await stopRename()
}

// ── type ──
const typeOpen = ref(false)
const draftType = ref('')
const typeOptions = computed(() => {
  const options = [
    ...BuiltinAuctionTypes.map((value) => ({
      value: value as string,
      label: t(`auctionTypes.${value}`),
    })),
    ...props.customTypes.map((c) => ({ value: `${customPrefix}${c.id}`, label: c.name })),
  ]
  // Keep the current custom type selectable even if it was deleted from settings.
  const current = meta.value?.type
  if (current && !options.some((o) => o.value === current))
    options.push({ value: current, label: typeText.value })
  return options
})

function openType(toggle: () => void) {
  draftType.value = meta.value?.type ?? 'other'
  toggle()
}

async function applyType(close: () => void) {
  const type = draftType.value
  const custom = props.customTypes.find((c) => `${customPrefix}${c.id}` === type)
  const payload: { type: string; typeLabel?: string } = { type }
  if (type.startsWith(customPrefix))
    payload.typeLabel = custom?.name ?? (type === meta.value?.type ? meta.value.typeLabel : '')
  const result = await retype.run('auction.setType', payload)
  if (result) close()
}
</script>

<template>
  <header v-if="meta" class="top-bar">
    <div class="top-bar__title">
      <div class="top-bar__row">
        <form
          v-if="editing"
          class="top-bar__rename"
          data-test="auction-rename-form"
          @submit.prevent="saveName"
          @keydown.esc.stop="stopRename"
        >
          <AInput
            ref="nameInput"
            v-model="draftName"
            :label="t('topBar.renameLabel')"
            hide-label
            :maxlength="MaxAuctionNameLength"
            size="sm"
          />
          <AIconButton
            type="submit"
            icon="check"
            variant="primary"
            size="sm"
            :label="t('topBar.save')"
            :soft-disabled="rename.busy.value"
          />
          <AIconButton
            icon="x"
            variant="ghost"
            size="sm"
            :label="t('topBar.cancel')"
            @click="stopRename"
          />
        </form>
        <template v-else>
          <h1 class="top-bar__name" data-test="auction-name">{{ meta.name }}</h1>
          <AIconButton
            v-if="canRename"
            ref="renameTrigger"
            icon="pencil"
            variant="ghost"
            size="sm"
            :label="t('topBar.rename')"
            data-test="auction-rename"
            @click="startRename"
          />
        </template>

        <APopover
          v-if="canRetype"
          v-model:open="typeOpen"
          :label="t('topBar.changeType')"
          :width="260"
        >
          <template #trigger="{ toggle, triggerProps }">
            <button
              type="button"
              class="top-bar__type"
              v-bind="triggerProps"
              :aria-label="`${t('topBar.changeType')}: ${typeText}`"
              data-test="auction-type"
              @click="openType(toggle)"
            >
              <AChip :type="chipType(meta.type)">{{ typeText }}</AChip>
            </button>
          </template>
          <template #default="{ close }">
            <form class="top-bar__type-form" @submit.prevent="applyType(close)">
              <ASelect
                v-model="draftType"
                :label="t('topBar.typeLabel')"
                :options="typeOptions"
                size="sm"
              />
              <AButton type="submit" size="sm" :loading="retype.busy.value">
                {{ t('topBar.applyType') }}
              </AButton>
            </form>
          </template>
        </APopover>
        <AChip v-else :type="chipType(meta.type)">{{ typeText }}</AChip>

        <ABadge v-if="store.isLive" tone="danger" dot="solid" size="md">{{
          t('topBar.live')
        }}</ABadge>
        <ABadge v-else tone="neutral" size="md">{{ t('topBar.ended') }}</ABadge>
      </div>
      <p class="top-bar__meta a-num">
        {{
          t('topBar.meta', {
            lots: fmt.count('lots', store.lotCount),
            bids: fmt.count('bids', store.bidCount),
          })
        }}
      </p>
    </div>

    <AStatusPill
      v-if="store.isLive"
      :status="connection.status"
      :aria-label="t('topBar.connectionLabel', { status: connection.text })"
      data-test="connection-pill"
    >
      {{ connection.text }}
    </AStatusPill>
    <TwitchStatusPill v-if="!moderated" />
    <BoardTeam />
    <TeamChangeAnnouncer />

    <div class="top-bar__actions">
      <AButton
        v-if="canReadLog"
        variant="secondary"
        icon-start="clock"
        data-test="top-log"
        @click="emit('log')"
      >
        {{ t('log.open') }}
      </AButton>
      <AButton
        v-if="caps.streamer()"
        variant="secondary"
        icon-start="plus"
        data-test="top-new-auction"
        @click="emit('newAuction')"
      >
        {{ t('topBar.newAuction') }}
      </AButton>
      <AButton
        v-if="canSpin"
        icon-start="target"
        href="/wheel"
        data-test="top-spin-wheel"
        @click="openWheel"
      >
        {{ t('topBar.spinWheel') }}
      </AButton>
      <AButton
        v-if="canEnd"
        variant="danger"
        icon-start="flag"
        data-test="top-end-auction"
        @click="emit('endAuction')"
      >
        {{ t('topBar.endAuction') }}
      </AButton>
    </div>
  </header>
</template>

<style scoped>
.top-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-4) var(--space-6);
  padding: var(--space-1) var(--space-1) 0;
}

.top-bar__title {
  display: flex;
  flex: 1 1 280px;
  flex-direction: column;
  gap: var(--space-0-5);
  min-width: 0;
}

.top-bar__row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2-5);
  min-width: 0;
}

.top-bar__name {
  font-family: var(--font-display);
  font-size: var(--font-size-6xl);
  font-weight: var(--font-weight-medium);
  line-height: var(--line-height-heading);
  overflow-wrap: anywhere;
}

.top-bar__rename {
  display: flex;
  align-items: center;
  gap: var(--space-1-5);
  min-width: 280px;
}

.top-bar__rename > :first-child {
  flex: 1 1 auto;
}

.top-bar__type {
  display: inline-flex;
  padding: 0;
  border: 0;
  border-radius: var(--radius-pill);
  background: transparent;
  color: inherit;
  cursor: pointer;
}

.top-bar__type-form {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.top-bar__meta {
  color: var(--color-text-2);
}

.top-bar__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}
</style>
