<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ABackLink,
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
import { MaxAuctionNameLength, type CustomAuctionType } from '@/shared/api/contract'
import { useAuctionStore } from '../store'
import { useAuctionHeader } from '../useAuctionHeader'
import { useBoardTable } from '../useBoardLayout'
import { ranOut } from '../useBoardTimer'
import { useCapabilities } from '../useCapabilities'
import { useCutText } from '../useCutText'
import { chipType } from '../auctionTypes'
import type { ModeratedBoard } from '../moderated'
import TwitchStatusPill from '@/features/integrations/components/TwitchStatusPill.vue'
import AuctionFacts from './AuctionFacts.vue'
import AuctionTypeDialog from './AuctionTypeDialog.vue'
import BoardTeam from './BoardTeam.vue'
import TeamChangeAnnouncer from './TeamChangeAnnouncer.vue'

/**
 * The board's header on a desktop, one line for the streamer and for a moderator (DT-03, DT-07):
 * the name, type and state, what needs attention (connection, Twitch), the team, the wheel and End;
 * the rest is behind "⋯". Below the table's width the type and End go there too. A moderator has
 * the way back in front and the slot `tabs` (board, dashboard). A phone has PhoneHeader.
 */
const props = withDefaults(
  defineProps<{
    customTypes?: CustomAuctionType[]
    /**
     * Another streamer's auction, opened from the moderator view (M4-08): the user's own Twitch
     * status and the wheel page (which spins the user's own auction) do not belong here.
     */
    moderated?: ModeratedBoard
  }>(),
  { customTypes: () => [], moderated: undefined },
)
const emit = defineEmits<{
  newAuction: []
  endAuction: []
  log: []
  leave: []
  logout: []
}>()

const { t } = useI18n()
const store = useAuctionStore()
const router = useRouter()
const caps = useCapabilities()
const roomy = useBoardTable()
const header = useAuctionHeader({
  get moderated() {
    return !!props.moderated
  },
  get customTypes() {
    return props.customTypes
  },
})
const { meta, typeText, metaText, canRename, canRetype, canSpin, canEnd, canNew, connection } =
  header
/** The log: a moderator reads the live auction's only (PD-16), the streamer an ended one's too. */
const canReadLog = computed(() => store.isLive || caps.streamer())
/** The wheel is the next step once the time is up; before that Start and the first bid are (DT-22). */
const wheelFirst = computed(
  () => store.isLive && store.lotCount > 0 && !!store.live && ranOut(store.live.timer),
)

const typeOpen = ref(false)
const typeDialog = ref(false)
watch(canRetype, (can) => {
  if (can) return
  typeOpen.value = false
  typeDialog.value = false
})

const menu = computed<MenuItem[]>(() => {
  const items: (MenuItem | false)[] = [
    canReadLog.value && { id: 'log', label: t('log.open'), icon: 'clock', test: 'top-log' },
    canNew.value &&
      store.isLive && {
        id: 'new',
        label: t('topBar.newAuction'),
        icon: 'plus',
        test: 'top-new-auction',
      },
    canRetype.value &&
      !roomy.value && {
        id: 'type',
        label: t('topBar.typeItem', { type: typeText.value }),
        icon: 'sliders',
        test: 'auction-type',
      },
    canEnd.value &&
      !roomy.value && {
        id: 'end',
        label: t('topBar.endAuction'),
        icon: 'flag',
        danger: true,
        test: 'top-end-auction',
      },
    !!props.moderated && {
      id: 'leave',
      label: t('moderating.leave'),
      icon: 'users',
      test: 'mod-leave',
    },
    !!props.moderated?.logout && {
      id: 'logout',
      label: t('common.logout'),
      icon: 'log-out',
      test: 'mod-logout',
    },
  ]
  return items.filter((item) => !!item)
})

function act(id: string) {
  if (id === 'log') emit('log')
  else if (id === 'new') emit('newAuction')
  else if (id === 'type') {
    header.startType()
    typeDialog.value = true
  } else if (id === 'leave') emit('leave')
  else if (id === 'logout') emit('logout')
  else emit('endAuction')
}

/** The wheel spins this auction's lots (M2-01); a normal link for new tabs, routed in place. */
function openWheel(event: MouseEvent) {
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return
  event.preventDefault()
  void router.push('/wheel')
}

/** A long name is cut at the end of the line; a click shows all of it. */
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
function openType(toggle: () => void) {
  header.startType()
  toggle()
}
async function applyType(close: () => void) {
  if (await header.applyType()) close()
}
</script>

<template>
  <header v-if="meta" class="top-bar" data-test="top-bar">
    <ABackLink
      v-if="moderated"
      :label="t('moderating.back')"
      :title="t('moderating.back')"
      to="/mod"
      icon-only
      class="top-bar__back"
      data-test="mod-back"
    />
    <div class="top-bar__title" :class="{ 'top-bar__title--whole': wholeName || editing }">
      <div class="top-bar__main" :class="{ 'top-bar__main--shared': moderated }">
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
            :title="t('topBar.save')"
            :soft-disabled="header.renameBusy.value"
          />
          <AIconButton
            icon="x"
            variant="ghost"
            size="sm"
            :label="t('topBar.cancel')"
            :title="t('topBar.cancel')"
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
              :title="nameCut && !wholeName ? meta.name : undefined"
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
            :title="t('topBar.rename')"
            data-test="auction-rename"
            @click="startRename"
          />
        </template>

        <template v-if="roomy">
          <APopover
            v-if="canRetype"
            v-model:open="typeOpen"
            :label="t('topBar.changeType')"
            :width="260"
            class="top-bar__chip"
          >
            <template #trigger="{ toggle, triggerProps }">
              <button
                type="button"
                class="top-bar__type"
                v-bind="triggerProps"
                :aria-label="`${t('topBar.changeType')}: ${typeText}`"
                :title="t('topBar.changeType')"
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
          <AChip v-else :type="chipType(meta.type)" :title="typeText" class="top-bar__chip">{{
            typeText
          }}</AChip>
        </template>

        <ABadge
          v-if="store.isLive"
          dot="solid"
          dot-color="var(--color-success)"
          size="md"
          class="top-bar__state"
          >{{ t('topBar.live') }}</ABadge
        >
        <ABadge v-else tone="neutral" size="md" class="top-bar__state">{{
          t('topBar.ended')
        }}</ABadge>
      </div>
      <p
        v-if="moderated"
        class="top-bar__meta top-bar__meta--whose"
        :title="`${moderated.streamer} · ${moderated.role}`"
        data-test="mod-streamer"
      >
        {{ moderated.streamer }} · {{ moderated.role }}
      </p>
      <p v-else class="top-bar__meta a-num" data-wraps-away data-test="top-bar-counts">
        {{ metaText }}
      </p>
    </div>

    <slot name="tabs" />
    <AStatusPill
      v-if="store.isLive && connection.status !== 'active'"
      :status="connection.status"
      class="top-bar__fixed"
      :aria-label="t('topBar.connectionLabel', { status: connection.text })"
      data-test="connection-pill"
    >
      {{ connection.text }}
    </AStatusPill>
    <TwitchStatusPill v-if="!moderated" class="top-bar__fixed" />
    <BoardTeam class="top-bar__fixed" />
    <TeamChangeAnnouncer />

    <AMenu
      :items="menu"
      :label="t('topBar.more')"
      :title="t('topBar.more')"
      data-test="top-more"
      @select="act"
    >
      <template #head><AuctionFacts :header="header" :moderated="moderated" /></template>
    </AMenu>
    <AButton
      v-if="canSpin"
      :variant="wheelFirst ? 'primary' : 'secondary'"
      icon-start="target"
      href="/wheel"
      data-test="top-spin-wheel"
      @click="openWheel"
    >
      {{ roomy ? t('topBar.spinWheel') : t('topBar.wheel') }}
    </AButton>
    <AButton
      v-if="canEnd && roomy"
      variant="danger"
      icon-start="flag"
      data-test="top-end-auction"
      @click="emit('endAuction')"
    >
      {{ t('topBar.endAuction') }}
    </AButton>
    <AuctionTypeDialog v-model:open="typeDialog" :header="header" />
  </header>
</template>

<style scoped>
.top-bar {
  --top-bar-height: var(--control-height-md);
  display: flex;
  align-items: flex-start;
  gap: var(--space-2-5);
  min-width: 0;
}

.top-bar > * {
  flex: none;
}

/* Lower than the buttons: in the middle of the line, also while a whole name takes two. */
.top-bar__fixed {
  margin-block: calc((var(--top-bar-height) - 32px) / 2);
}

.top-bar__back {
  margin-inline: calc(-1 * var(--space-3)) calc(-1 * var(--space-2));
}

/*
 * One line high: the counts stand beside the name where there is room, else they fall to a second
 * line that is not shown ("⋯" has them). The padding leaves room for focus rings.
 */
.top-bar > .top-bar__title {
  display: flex;
  flex: 1 1 0;
  flex-wrap: wrap;
  gap: var(--space-2) var(--space-2-5);
  min-width: 0;
  height: calc(var(--top-bar-height) + 2 * var(--space-1));
  margin: calc(-1 * var(--space-1));
  padding: var(--space-1);
  overflow: hidden;
}

.top-bar > .top-bar__title--whole {
  height: auto;
}

.top-bar__main {
  display: flex;
  flex: 0 1 auto;
  align-items: center;
  gap: var(--space-2-5);
  max-width: 100%;
  min-height: var(--top-bar-height);
}

/* A moderator always sees whose auction this is: that line gets shorter, it never goes. */
.top-bar__main--shared {
  max-width: calc(100% - 140px - var(--space-2-5));
}

.top-bar__name {
  flex: 0 1 auto;
  min-width: 0;
  font-family: var(--font-display);
  font-size: var(--font-size-6xl);
  font-weight: var(--font-weight-medium);
  line-height: var(--line-height-heading);
}

/* A button only when the name is cut; both look and measure the same. */
.top-bar__name-box {
  display: block;
  width: 100%;
  padding: 0;
  border: 0;
  border-radius: var(--radius-xs);
  background: none;
  color: inherit;
  font: inherit;
  letter-spacing: inherit;
  text-align: start;
}

.top-bar__name-text {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.top-bar__name-text--whole {
  overflow-wrap: anywhere;
  white-space: normal;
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

/* A custom type of up to 40 characters ends in an ellipsis before the name does. */
.top-bar__chip {
  flex: 0 8 auto;
  min-width: 84px;
  max-width: 180px;
}

.top-bar__type {
  display: inline-flex;
  min-width: 0;
  max-width: 100%;
  padding: 0;
  border: 0;
  border-radius: var(--radius-pill);
  background: transparent;
  color: inherit;
  cursor: pointer;
}

.top-bar__type:hover > :deep(.a-chip) {
  background: var(--color-surface-2);
}

.top-bar__state {
  flex: none;
}

.top-bar__type-form {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.top-bar__meta {
  color: var(--color-text-2);
  line-height: var(--top-bar-height);
  white-space: nowrap;
}

.top-bar__meta--whose {
  flex: 1 1 140px;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* A finger gets 44 px without the chip growing. */
@media (pointer: coarse) {
  .top-bar__type {
    margin-block: calc((28px - var(--touch-target-min)) / 2);
    padding-block: calc((var(--touch-target-min) - 28px) / 2);
  }
}
</style>
