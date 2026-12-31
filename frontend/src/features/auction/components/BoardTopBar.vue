<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ABadge,
  AButton,
  AChip,
  AIconButton,
  AInput,
  AMenu,
  APopover,
  ASelect,
  AStatusPill,
  type MenuItem,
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
import { useIntegrationsStore } from '@/features/integrations/store'
import { pillOf } from '@/features/integrations/status'
import TwitchStatusPill from '@/features/integrations/components/TwitchStatusPill.vue'
import BoardTeam from './BoardTeam.vue'
import TeamChangeAnnouncer from './TeamChangeAnnouncer.vue'

/**
 * Board header (design 1): name, type, status, connection and the auction-level actions. On a phone
 * (`compact`, UX-07) one action stays out, spinning the wheel, and one status: what needs
 * attention, or that everything is connected. The log is a tab there.
 */
const props = withDefaults(
  defineProps<{
    customTypes?: CustomAuctionType[]
    /**
     * Another streamer's auction, opened from the moderator view (M4-08): the user's own Twitch
     * status and the wheel page (which spins the user's own auction) do not belong here.
     */
    moderated?: boolean
    compact?: boolean
  }>(),
  { customTypes: () => [], moderated: false, compact: false },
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
const metaText = computed(() =>
  t('topBar.meta', {
    lots: fmt.count('lots', store.lotCount),
    bids: fmt.count('bids', store.bidCount),
  }),
)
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

const integrations = useIntegrationsStore()
/** Twitch has something to say: trouble, or redemptions to settle. */
const twitchNews = computed(
  () =>
    integrations.connected &&
    (pillOf(integrations.twitch) !== 'active' || integrations.unsettled > 0),
)
const showTwitch = computed(() => !props.moderated && (!props.compact || twitchNews.value))
const showConnection = computed(
  () =>
    store.isLive && (!props.compact || connection.value.status !== 'active' || !showTwitch.value),
)

const canNew = computed(() => caps.streamer())
/** On a phone one button stays out: the wheel, or the next auction once this one is over. */
const newFirst = computed(() => props.compact && !store.isLive && canNew.value)

const menu = computed<MenuItem[]>(() => {
  const items: MenuItem[] = []
  if (canRename.value)
    items.push({
      id: 'rename',
      label: t('topBar.rename'),
      icon: 'pencil',
      test: 'auction-rename',
    })
  if (canNew.value && !newFirst.value)
    items.push({
      id: 'new',
      label: t('topBar.newAuction'),
      icon: 'plus',
      test: 'top-new-auction',
    })
  if (canSpin.value && newFirst.value)
    items.push({
      id: 'spin',
      label: t('topBar.spinWheel'),
      icon: 'target',
      test: 'top-spin-wheel',
    })
  if (canEnd.value)
    items.push({
      id: 'end',
      label: t('topBar.endAuction'),
      icon: 'flag',
      danger: true,
      test: 'top-end-auction',
    })
  return items
})

function act(id: string) {
  if (id === 'rename') void startRename()
  else if (id === 'new') emit('newAuction')
  else if (id === 'spin') void router.push('/wheel')
  else emit('endAuction')
}

/** A long name shows two lines; a tap shows all of it. */
const wholeName = ref(false)
const nameEl = ref<HTMLElement>()
const nameCut = ref(false)
function measureName() {
  const el = nameEl.value
  if (el && !wholeName.value) nameCut.value = el.scrollHeight > el.clientHeight + 1
}
let sizes: ResizeObserver | undefined
watch(nameEl, (el) => {
  sizes?.disconnect()
  if (!el || typeof ResizeObserver === 'undefined') return
  sizes = new ResizeObserver(measureName)
  sizes.observe(el)
})
watch(
  () => meta.value?.name,
  () => {
    wholeName.value = false
    void nextTick(measureName)
  },
)
onBeforeUnmount(() => sizes?.disconnect())

// ── rename ──
const editing = ref(false)
const draftName = ref('')
const nameInput = ref<InstanceType<typeof AInput>>()
const renameTrigger = ref<InstanceType<typeof AIconButton>>()
const moreMenu = ref<InstanceType<typeof AMenu>>()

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
  const back = (renameTrigger.value ?? moreMenu.value)?.$el as HTMLElement | undefined
  ;(back?.matches('button') ? back : back?.querySelector('button'))?.focus()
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
  <header v-if="meta" class="top-bar" :class="{ 'top-bar--compact': compact }">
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
            v-if="canRename && !compact"
            ref="renameTrigger"
            icon="pencil"
            variant="ghost"
            size="sm"
            :label="t('topBar.rename')"
            data-test="auction-rename"
            @click="startRename"
          />
        </template>

        <AMenu
          v-if="compact && !editing && menu.length"
          ref="moreMenu"
          :items="menu"
          :label="t('topBar.more')"
          variant="ghost"
          size="md"
          class="top-bar__more"
          data-test="top-more"
          @select="act"
        />
        <span v-if="compact" class="top-bar__break" />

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

        <ABadge v-if="store.isLive" dot="solid" dot-color="var(--color-success)" size="md">{{
          t('topBar.live')
        }}</ABadge>
        <ABadge v-else tone="neutral" size="md">{{ t('topBar.ended') }}</ABadge>
        <AStatusPill
          v-if="compact && showConnection"
          size="md"
          :status="connection.status"
          :aria-label="t('topBar.connectionLabel', { status: connection.text })"
          data-test="connection-pill"
        >
          {{ connection.text }}
        </AStatusPill>
        <span v-if="compact" class="top-bar__meta a-num">{{ metaText }}</span>
      </div>
      <p v-if="!compact" class="top-bar__meta a-num">
        {{ metaText }}
      </p>
    </div>

    <AStatusPill
      v-if="!compact && showConnection"
      :status="connection.status"
      :aria-label="t('topBar.connectionLabel', { status: connection.text })"
      data-test="connection-pill"
    >
      {{ connection.text }}
    </AStatusPill>
    <!-- Mounted while hidden: it loads the status that decides whether it shows. -->
    <TwitchStatusPill v-if="!moderated" v-show="showTwitch" />
    <BoardTeam v-if="!compact" />
    <TeamChangeAnnouncer />

    <div v-if="!compact || canSpin" class="top-bar__actions">
      <AButton
        v-if="!compact && canReadLog"
        variant="secondary"
        icon-start="clock"
        data-test="top-log"
        @click="emit('log')"
      >
        {{ t('log.open') }}
      </AButton>
      <AButton
        v-if="canNew && (!compact || newFirst)"
        :variant="newFirst ? 'primary' : 'secondary'"
        icon-start="plus"
        data-test="top-new-auction"
        @click="emit('newAuction')"
      >
        {{ t('topBar.newAuction') }}
      </AButton>
      <AButton
        v-if="canSpin && !newFirst"
        icon-start="target"
        href="/wheel"
        data-test="top-spin-wheel"
        @click="openWheel"
      >
        {{ t('topBar.spinWheel') }}
      </AButton>
      <AButton
        v-if="!compact && canEnd"
        variant="danger"
        icon-start="flag"
        data-test="top-end-auction"
        @click="emit('endAuction')"
      >
        {{ t('topBar.endAuction') }}
      </AButton>
      <!-- A moderator's phone has a Team tab. -->
      <BoardTeam v-if="compact && !moderated" />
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

.top-bar--compact {
  gap: var(--space-2) var(--space-3);
  padding-inline: 0;
}

.top-bar--compact .top-bar__title {
  flex-basis: 100%;
}

.top-bar--compact .top-bar__row {
  gap: var(--space-2);
}

/* The name and its "⋯" share the first line, the labels start the next. */
.top-bar--compact .top-bar__name {
  flex: 1 1 0;
  min-width: 0;
  font-size: var(--font-size-3xl);
}

.top-bar--compact .top-bar__rename {
  flex: 1 1 100%;
}

.top-bar__more {
  align-self: flex-start;
}

.top-bar__break {
  flex-basis: 100%;
}

.top-bar--compact .top-bar__actions {
  flex: 1 1 100%;
}

.top-bar--compact .top-bar__actions {
  align-items: center;
  flex-wrap: nowrap;
}

.top-bar--compact .top-bar__actions > .a-button {
  flex: 1 1 auto;
}

/* A finger gets 44 px without the chip growing. */
@media (pointer: coarse) {
  .top-bar__type {
    margin-block: calc((28px - var(--touch-target-min)) / 2);
    padding-block: calc((var(--touch-target-min) - 28px) / 2);
  }
}
</style>
