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
import { MaxAuctionNameLength, type CustomAuctionType } from '@/shared/api/contract'
import { useAuctionStore } from '../store'
import { useAuctionHeader } from '../useAuctionHeader'
import { useCapabilities } from '../useCapabilities'
import { useCutText } from '../useCutText'
import { chipType } from '../auctionTypes'
import TwitchStatusPill from '@/features/integrations/components/TwitchStatusPill.vue'
import BoardTeam from './BoardTeam.vue'
import TeamChangeAnnouncer from './TeamChangeAnnouncer.vue'

/**
 * Board header on a desktop (design 1): name, type, status and the auction-level actions, and the
 * connection when something is wrong with it (PG-18). A phone has PhoneHeader.
 */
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
const store = useAuctionStore()
const router = useRouter()
const caps = useCapabilities()
const header = useAuctionHeader(props)
const { meta, typeText, metaText, canRename, canRetype, canSpin, canEnd, canNew, connection } =
  header
/** The log: a moderator reads the live auction's only (PD-16), the streamer an ended one's too. */
const canReadLog = computed(() => store.isLive || caps.streamer())
/** The wheel is the next step while there is something to spin (PG-10, PG-20). */
const wheelFirst = computed(() => store.isLive && store.lotCount > 0)

/** The wheel spins this auction's lots (M2-01); a normal link for new tabs, routed in place. */
function openWheel(event: MouseEvent) {
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return
  event.preventDefault()
  void router.push('/wheel')
}

/** A long name shows two lines; a tap shows all of it. */
const nameEl = ref<HTMLElement>()
const { cut: nameCut, whole: wholeName } = useCutText(nameEl, () => meta.value?.name)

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

/** Leaves the rename form and puts focus back on the button that opened it. */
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
  if (await header.rename(draftName.value)) await stopRename()
}

// ── type ──
const typeOpen = ref(false)
function openType(toggle: () => void) {
  header.startType()
  toggle()
}
async function applyType(close: () => void) {
  if (await header.applyType()) close()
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
            :soft-disabled="header.renameBusy.value"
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
          <h1 class="top-bar__name" data-test="auction-name">
            <component
              :is="nameCut ? 'button' : 'span'"
              :type="nameCut ? 'button' : undefined"
              class="top-bar__name-box"
              :aria-expanded="nameCut ? wholeName : undefined"
              v-on="nameCut ? { click: () => (wholeName = !wholeName) } : {}"
            >
              <span
                ref="nameEl"
                class="top-bar__name-text"
                :class="{ 'top-bar__name-text--whole': wholeName }"
                >{{ meta.name }}</span
              >
            </component>
          </h1>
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
                v-model="header.draftType.value"
                :label="t('topBar.typeLabel')"
                :options="header.typeOptions.value"
                size="sm"
              />
              <AButton type="submit" size="sm" :loading="header.typeBusy.value">
                {{ t('topBar.applyType') }}
              </AButton>
            </form>
          </template>
        </APopover>
        <AChip v-else :type="chipType(meta.type)">{{ typeText }}</AChip>

        <ABadge v-if="store.isLive" dot="solid" dot-color="var(--color-success)" size="md">{{
          t('topBar.live')
        }}</ABadge>
        <ABadge v-else tone="neutral" size="md">{{ t('topBar.ended') }}</ABadge>
        <p class="top-bar__meta a-num">{{ metaText }}</p>
      </div>
    </div>

    <AStatusPill
      v-if="store.isLive && connection.status !== 'active'"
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
        v-if="canNew && store.isLive"
        variant="secondary"
        icon-start="plus"
        data-test="top-new-auction"
        @click="emit('newAuction')"
      >
        {{ t('topBar.newAuction') }}
      </AButton>
      <AButton
        v-if="canSpin"
        :variant="wheelFirst ? 'primary' : 'secondary'"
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

/* A button only when the name is cut; both look and measure the same. */
.top-bar__name-box {
  display: block;
  width: 100%;
  padding: 0;
  border: 0;
  background: none;
  color: inherit;
  font: inherit;
  letter-spacing: inherit;
  text-align: start;
}

.top-bar__name-text {
  display: -webkit-box;
  overflow: hidden;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
}

.top-bar__name-text--whole {
  display: block;
}

.top-bar__rename {
  display: flex;
  flex: 0 1 420px;
  align-items: center;
  gap: var(--space-1-5);
  min-width: 0;
}

.top-bar__rename > :first-child {
  flex: 1 1 auto;
}

.top-bar__type {
  min-width: 0;
  max-width: 100%;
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

/* A finger gets 44 px without the chip growing. */
@media (pointer: coarse) {
  .top-bar__type {
    margin-block: calc((28px - var(--touch-target-min)) / 2);
    padding-block: calc((var(--touch-target-min) - 28px) / 2);
  }
}
</style>
