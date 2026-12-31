<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter, type RouteLocationRaw } from 'vue-router'
import {
  ABackLink,
  AButton,
  AChip,
  AMenu,
  AModal,
  ASelect,
  type MenuItem,
  type StatusTone,
} from '@/shared/ui'
import { MaxAuctionNameLength, type CustomAuctionType } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { useIntegrationsStore } from '@/features/integrations/store'
import { pillOf, statusOf, statusText } from '@/features/integrations/status'
import { chipType } from '../auctionTypes'
import { useAuctionStore } from '../store'
import { useAuctionHeader } from '../useAuctionHeader'
import type { BoardTimerProps } from '../useBoardTimer'
import { useCutText } from '../useCutText'
import { useTeamMembers } from '../useTeamMembers'
import PhoneClock from './PhoneClock.vue'
import PromptSheet from './PromptSheet.vue'
import TeamChangeAnnouncer from './TeamChangeAnnouncer.vue'
import TeamList from './TeamList.vue'

/**
 * The board's header on a phone (PG-01, PG-02), one line for the streamer and for a moderator: the
 * name with its state under it, the wheel, and "⋯" with everything else. What needs the owner
 * (offline, Twitch, redemptions to settle) takes the state's place in words, and a tap opens it.
 */
export interface ModeratedBoard {
  streamer: string
  /** "you are Co-host" */
  role: string
  /** The streamer's dashboard; left out without the right to see amounts. */
  dashboard?: RouteLocationRaw
  /** This viewer has no other place to log out: a moderator without a channel of their own. */
  logout?: boolean
}

const props = defineProps<{
  customTypes?: CustomAuctionType[]
  /** Another streamer's auction, opened from the moderator view (M4-08). */
  moderated?: ModeratedBoard
  /** Set for a viewer who can only read the timer: the time stands here and stays in view. */
  clock?: BoardTimerProps
}>()
const emit = defineEmits<{ newAuction: []; endAuction: []; logout: [] }>()

const { t } = useI18n()
const fmt = useFormat()
const router = useRouter()
const store = useAuctionStore()
const header = useAuctionHeader({
  get moderated() {
    return !!props.moderated
  },
  get customTypes() {
    return props.customTypes
  },
})
const { meta, connection } = header

const integrations = useIntegrationsStore()
// Decides whether something waits for the owner; a moderator's own Twitch does not belong here.
if (!props.moderated) void integrations.ensureLoaded().catch(() => {})
const twitch = computed(() =>
  !props.moderated && integrations.connected ? integrations.twitch : undefined,
)

const toSettle = computed(() =>
  integrations.unsettled > 0
    ? t('topBar.toSettle', { n: fmt.num(integrations.unsettled) }, integrations.unsettled)
    : '',
)
/** What needs the owner now, the worst first; two things share the line in short words. */
const alert = computed<{ tone: StatusTone; text: string; to?: RouteLocationRaw } | null>(() => {
  if (store.isLive && connection.value.status !== 'active')
    return {
      tone: connection.value.status === 'error' ? 'danger' : 'warning',
      text: connection.value.text,
    }
  if (!twitch.value) return null
  if (pillOf(twitch.value) !== 'active') {
    const status = statusOf(twitch.value)
    return {
      tone: pillOf(twitch.value) === 'error' ? 'danger' : 'warning',
      text: [
        t(`topBar.twitch.${status}`),
        integrations.unsettled > 0
          ? t('topBar.toSettleShort', { n: fmt.num(integrations.unsettled) })
          : '',
      ]
        .filter(Boolean)
        .join(' · '),
      to: { path: '/settings', hash: '#twitch' },
    }
  }
  return toSettle.value ? { tone: 'warning', text: toSettle.value, to: '/redemptions' } : null
})

const nameEl = ref<HTMLElement>()
const { cut, whole } = useCutText(nameEl, () => meta.value?.name)
/** The whole block is one target: it opens what needs the owner, else the rest of a long name. */
const nameOpens = computed(() => cut.value && !alert.value?.to)

const stateText = computed(() => (store.isLive ? t('topBar.live') : t('topBar.ended')))
/** An auction without lots has nothing to spin: the wheel waits behind "⋯". */
const wheelFirst = computed(() => store.isLive && header.canSpin.value && store.lotCount > 0)

const { members, shown: teamShown } = useTeamMembers()
const teamOpen = ref(false)
const typeOpen = ref(false)
const renameOpen = ref(false)
watch(header.canRename, (can) => {
  if (!can) renameOpen.value = false
})
watch(header.canRetype, (can) => {
  if (!can) typeOpen.value = false
})

const menu = computed<MenuItem[]>(() => {
  const items: (MenuItem | false | undefined)[] = [
    twitch.value && {
      id: 'twitch',
      label: [t('topBar.twitchItem', { status: statusText(twitch.value, t) }), toSettle.value]
        .filter(Boolean)
        .join(' · '),
      icon: 'coins',
      test: 'top-twitch',
    },
    // A moderator's phone has a Team tab.
    !props.moderated &&
      teamShown.value && {
        id: 'team',
        label: t('topBar.teamLabel', { n: members.value.length }, members.value.length),
        icon: 'users',
        test: 'top-team',
      },
    !!props.moderated?.dashboard && {
      id: 'dashboard',
      label: t('dashboard.tabs.dashboard'),
      icon: 'chart',
      test: 'mod-tab-dashboard',
    },
    header.canRetype.value && {
      id: 'type',
      label: t('topBar.typeItem', { type: header.typeText.value }),
      icon: 'sliders',
      test: 'auction-type',
    },
    header.canRename.value && {
      id: 'rename',
      label: t('topBar.rename'),
      icon: 'pencil',
      test: 'auction-rename',
    },
    header.canSpin.value &&
      !wheelFirst.value && {
        id: 'spin',
        label: t('topBar.spinWheel'),
        icon: 'target',
        test: 'top-spin-wheel',
      },
    header.canNew.value && {
      id: 'new',
      label: t('topBar.newAuction'),
      icon: 'plus',
      test: 'top-new-auction',
    },
    header.canEnd.value && {
      id: 'end',
      label: t('topBar.endAuction'),
      icon: 'flag',
      danger: true,
      test: 'top-end-auction',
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
  if (id === 'twitch') void router.push('/redemptions')
  else if (id === 'team') teamOpen.value = true
  else if (id === 'dashboard' && props.moderated?.dashboard)
    void router.push(props.moderated.dashboard)
  else if (id === 'type') {
    header.startType()
    typeOpen.value = true
  } else if (id === 'rename') renameOpen.value = true
  else if (id === 'spin') void router.push('/wheel')
  else if (id === 'new') emit('newAuction')
  else if (id === 'logout') emit('logout')
  else emit('endAuction')
}

async function saveName(name: string) {
  if (await header.rename(name)) renameOpen.value = false
}
async function saveType() {
  if (await header.applyType()) typeOpen.value = false
}

/** The wheel is a normal link for new tabs, routed in place. */
function openWheel(event: MouseEvent) {
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return
  event.preventDefault()
  void router.push('/wheel')
}
</script>

<template>
  <header
    v-if="meta"
    class="phone-header"
    :class="{ 'phone-header--sticky': clock }"
    data-test="phone-header"
  >
    <ABackLink
      v-if="moderated"
      :label="t('moderating.back')"
      to="/mod"
      icon-only
      class="phone-header__back"
      data-test="mod-back"
    />
    <div class="phone-header__title">
      <h1 class="phone-header__name" data-test="auction-name">
        <component
          :is="nameOpens ? 'button' : 'span'"
          :type="nameOpens ? 'button' : undefined"
          class="phone-header__name-box"
          :class="{ 'phone-header__over': nameOpens }"
          :aria-expanded="nameOpens ? whole : undefined"
          v-on="nameOpens ? { click: () => (whole = !whole) } : {}"
        >
          <span
            ref="nameEl"
            class="phone-header__name-text"
            :class="{ 'phone-header__name-text--whole': whole }"
            >{{ meta.name }}</span
          >
        </component>
      </h1>
      <RouterLink
        v-if="alert?.to"
        :to="alert.to"
        class="phone-header__state phone-header__state--alert phone-header__over"
        :class="`phone-header__state--${alert.tone}`"
        data-test="phone-header-alert"
      >
        <span class="phone-header__dot" aria-hidden="true" />
        <span>{{ alert.text }}</span>
      </RouterLink>
      <p
        v-else-if="alert"
        class="phone-header__state phone-header__state--alert"
        :class="`phone-header__state--${alert.tone}`"
        role="status"
        data-test="phone-header-alert"
      >
        <span class="phone-header__dot" aria-hidden="true" />
        <span>{{ alert.text }}</span>
      </p>
      <p v-else class="phone-header__state a-num" data-test="phone-header-state">
        <span
          class="phone-header__dot"
          :class="{ 'phone-header__dot--off': !store.isLive }"
          aria-hidden="true"
        />
        <span class="phone-header__facts" data-test="mod-streamer">
          <template v-if="moderated">{{ moderated.streamer }} · {{ moderated.role }}</template>
          <template v-else
            >{{ stateText }} · {{ header.lotsText.value
            }}<span class="phone-header__bids"> · {{ header.bidsText.value }}</span></template
          >
        </span>
      </p>
    </div>

    <PhoneClock v-if="clock" v-bind="clock" />
    <AButton
      v-if="wheelFirst"
      icon-start="target"
      href="/wheel"
      class="phone-header__wheel"
      data-test="top-spin-wheel"
      @click="openWheel"
    >
      {{ t('topBar.wheel') }}
    </AButton>
    <AMenu :items="menu" :label="t('topBar.more')" data-test="top-more" @select="act">
      <template #head>
        <p class="phone-header__whole">{{ meta.name }}</p>
        <p v-if="moderated" class="phone-header__muted">
          {{ t('moderating.streamerBoard', { name: moderated.streamer }) }} · {{ moderated.role }}
        </p>
        <p class="phone-header__muted a-num">{{ stateText }} · {{ header.metaText.value }}</p>
        <p v-if="store.isLive" class="phone-header__muted" data-test="connection-pill">
          {{ t('topBar.connectionLabel', { status: connection.text }) }}
        </p>
        <AChip v-if="!header.canRetype.value" :type="chipType(meta.type)">{{
          header.typeText.value
        }}</AChip>
      </template>
    </AMenu>

    <TeamChangeAnnouncer />
    <PromptSheet
      v-model:open="renameOpen"
      :title="t('topBar.rename')"
      :label="t('topBar.renameLabel')"
      :submit-label="t('topBar.save')"
      :initial="meta.name"
      :maxlength="MaxAuctionNameLength"
      :busy="header.renameBusy.value"
      @submit="saveName"
    />
    <AModal
      v-model:open="typeOpen"
      :title="t('topBar.changeType')"
      :close-label="t('tableTools.close')"
      size="sm"
      initial-focus="select"
    >
      <form class="phone-header__form" data-test="auction-type-form" @submit.prevent="saveType">
        <ASelect
          v-model="header.draftType.value"
          :label="t('topBar.typeLabel')"
          :options="header.typeOptions.value"
        />
        <AButton type="submit" block :loading="header.typeBusy.value">
          {{ t('topBar.applyType') }}
        </AButton>
      </form>
    </AModal>
    <AModal
      v-if="!moderated"
      v-model:open="teamOpen"
      :title="t('topBar.team')"
      :close-label="t('tableTools.close')"
      size="sm"
    >
      <TeamList :members="members" />
    </AModal>
  </header>
</template>

<style scoped>
.phone-header {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  min-height: var(--touch-target-min);
}

.phone-header--sticky {
  position: sticky;
  top: 0;
  z-index: var(--z-sticky);
  margin-block: calc(-1 * var(--space-2));
  padding-block: var(--space-2);
  background: var(--color-bg);
}

/* The arrow stands at the page's edge, its target reaches into the margin. */
.phone-header__back {
  margin-inline: calc(-1 * var(--space-3)) calc(-1 * var(--space-2));
}

.phone-header__title {
  position: relative;
  flex: 1 1 0;
  min-width: 0;
  container-type: inline-size;
}

.phone-header__name {
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
}

.phone-header__name-box {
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

.phone-header__name-text {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.phone-header__name-text--whole {
  overflow-wrap: anywhere;
  white-space: normal;
}

/* The name and the line under it are one target. */
.phone-header__over::after {
  position: absolute;
  inset: 0;
  content: '';
}

.phone-header__state {
  display: flex;
  align-items: center;
  gap: var(--space-1-5);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
  text-decoration: none;
}

.phone-header__state--warning {
  color: var(--color-warning);
}

.phone-header__state--danger {
  color: var(--color-danger);
}

.phone-header__facts {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.phone-header__dot {
  flex: none;
  width: 7px;
  height: 7px;
  border-radius: var(--radius-pill);
  background: var(--color-success);
}

.phone-header__dot--off {
  background: var(--color-text-3);
}

.phone-header__state--alert .phone-header__dot {
  background: currentcolor;
}

.phone-header__wheel {
  padding-inline: var(--space-3);
}

.phone-header__whole {
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.phone-header__muted {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
  overflow-wrap: anywhere;
}

.phone-header__form {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

/* 320 px: the tabs count the lots and the bids that wait; all bids are behind "⋯". */
@container (max-width: 159px) {
  .phone-header__bids {
    display: none;
  }
}
</style>
