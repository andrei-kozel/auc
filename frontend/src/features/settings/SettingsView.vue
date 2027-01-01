<script setup lang="ts">
import {
  computed,
  nextTick,
  onBeforeUnmount,
  onMounted,
  reactive,
  ref,
  shallowRef,
  watch,
} from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ABackLink,
  ABanner,
  AButton,
  AButtonRow,
  APageTitle,
  ASelect,
  ASkeleton,
  ASwitch,
  useToast,
} from '@/shared/ui'
import { useMediaQuery } from '@/shared/lib/useMediaQuery'
import { MaxTimerMs, type Settings } from '@/shared/api/contract'
import AppShell from '@/features/shell/AppShell.vue'
import { commandErrorMessage } from '@/features/auction/commandErrors'
import { useFormat } from '@/shared/i18n/format'
import { SettingsConflictError, mergeSettings, useSettingsStore } from './store'
import { getRealtimeClient, onRealtimeOpen } from '@/shared/api/ws'
import DurationField from './components/DurationField.vue'
import SettingRow from './components/SettingRow.vue'
import AuctionTypesSection from './components/AuctionTypesSection.vue'
import AppearanceSection from './components/AppearanceSection.vue'
import HotkeysSection from './components/HotkeysSection.vue'
import WheelSection from './components/WheelSection.vue'
import BidsSection from './components/BidsSection.vue'
import TwitchConnectCard from '@/features/integrations/components/TwitchConnectCard.vue'
import RewardsEditor from '@/features/integrations/components/RewardsEditor.vue'
import ModeratorsSection from '@/features/moderators/components/ModeratorsSection.vue'
import PublicPageSection from './components/PublicPageSection.vue'
import AISection from '@/features/ai/components/AISection.vue'
import { aiApi } from '@/features/ai/api'
import type { AIStatus } from '@/shared/api/generated/dto'
import SettingsSections from './components/SettingsSections.vue'
import SettingsList from './components/SettingsList.vue'
import { usePhoneSections } from './usePhoneSections'
import { useIntegrationsStore } from '@/features/integrations/store'
import { useAuthStore } from '@/features/auth/store'
import { RouterLink } from 'vue-router'

/**
 * /settings (design 7, M1-03/05/09/11). Server settings are edited as a draft and saved with
 * their version; appearance and hotkeys apply at once and stay in this browser. A wide screen
 * shows one long page; a phone a list of sections with one of them open at a time (UX-29).
 */
const { t } = useI18n()
const wide = useMediaQuery('(min-width: 900px)')
const fmt = useFormat()
const toast = useToast()
const store = useSettingsStore()
const auth = useAuthStore()
const integrations = useIntegrationsStore()

const second = 1000
const minute = 60 * second
const draft = ref<Settings>(structuredClone(store.settings) as Settings)
const invalid = reactive(new Set<string>())
/** Bumped whenever the draft is replaced wholesale, so fields drop text they could not parse. */
const resetKey = ref(0)

/** The settings the draft was started from: what "my changes" are measured against. */
let base = structuredClone(store.settings) as Settings

function replaceDraft(next: Settings) {
  base = structuredClone(next) as Settings
  draft.value = structuredClone(next) as Settings
  invalid.clear()
  resetKey.value += 1
}

const dirty = computed(() => JSON.stringify(draft.value) !== JSON.stringify(store.settings))

/** Settings changed in another tab or browser while this draft has unsaved edits. */
const remoteChanged = ref(false)

watch(
  () => store.settings,
  (next, previous) => {
    const draftJson = JSON.stringify(draft.value)
    if (draftJson === JSON.stringify(next)) {
      remoteChanged.value = false
      return
    }
    // Untouched: simply follow. Edited: keep the edits and let the user choose.
    if (draftJson === JSON.stringify(previous)) replaceDraft(next)
    else remoteChanged.value = true
  },
)

function useTheirs() {
  replaceDraft(store.settings)
  remoteChanged.value = false
}

function keepMine() {
  // The newer settings plus only what this draft changed: another tab's change to a field this
  // draft never touched is kept, not silently reverted on save.
  const theirs = structuredClone(store.settings) as Settings
  draft.value = mergeSettings(base, JSON.parse(JSON.stringify(draft.value)) as Settings, theirs)
  base = theirs
  remoteChanged.value = false
}

function valid(field: string, ok: boolean) {
  if (ok) invalid.delete(field)
  else invalid.add(field)
}

/** Whether the operator offers AI checks; unknown (not loaded, failed) shows nothing about AI. */
const aiStatus = shallowRef<AIStatus>()
const aiKnown = ref(false)

async function loadAIStatus() {
  try {
    aiStatus.value = await aiApi.status()
  } catch {
    aiStatus.value = undefined
  } finally {
    aiKnown.value = true
  }
}

/**
 * Every section waits until it is known which ones there are and the first ones can be filled in:
 * later ones shown earlier would be pushed down under the reader's finger (UX-25).
 */
const settled = ref(false)
watch(
  () => aiKnown.value && (store.status === 'ready' || store.status === 'error'),
  (known) => {
    if (known) settled.value = true
  },
)

const toc = computed(() => [
  { id: 'timer', label: t('settings.timer.title') },
  { id: 'display', label: t('settings.display.title') },
  { id: 'types', label: t('auctionTypesSettings.title') },
  { id: 'wheel', label: t('wheelSettings.title') },
  { id: 'bids', label: t('bidsSettings.title') },
  { id: 'twitch', label: t('integrations.title') },
  ...(aiStatus.value?.available ? [{ id: 'ai', label: t('aiSettings.title') }] : []),
  { id: 'moderators', label: t('moderators.title') },
  { id: 'public', label: t('publicPage.title') },
  { id: 'appearance', label: t('appearance.title') },
  { id: 'hotkeys', label: t('hotkeys.title') },
  { id: 'account', label: t('accountSettings.title') },
])

const { phone, section, linked, listed, shown, open, toList } = usePhoneSections(() =>
  toc.value.map((item) => item.id),
)

/** On a phone the keyboard shortcuts come last: it has no keyboard (PG-17). */
const phoneList = computed(() => [
  ...toc.value.filter((item) => item.id !== 'hotkeys'),
  ...toc.value.filter((item) => item.id === 'hotkeys'),
])

/** The sections of the settings draft: the ones the save bar is for. */
const draftSections = ['timer', 'display', 'types', 'wheel', 'bids']
const drafting = computed(() => !section.value || draftSections.includes(section.value))

// A link to a section on the long page: the browser found nothing to scroll to while it loaded.
watch(settled, async () => {
  if (phone.value || !linked.value) return
  await nextTick()
  const target = document.getElementById(linked.value)
  target?.scrollIntoView?.()
  if (target) holdInView(target)
})

const content = ref<HTMLElement>()
const userActs = ['wheel', 'touchmove', 'keydown', 'pointerdown'] as const
let held: ResizeObserver | undefined
let heldFor: ReturnType<typeof setTimeout> | undefined

/**
 * The sections above the linked one (rewards, moderators) still load, and push it down as they
 * grow: it is brought back until the user does something, for 5 seconds at most.
 */
function holdInView(target: HTMLElement) {
  if (typeof ResizeObserver === 'undefined' || !content.value) return
  held = new ResizeObserver(() => target.scrollIntoView())
  held.observe(content.value)
  for (const act of userActs) window.addEventListener(act, letGo, { passive: true })
  heldFor = setTimeout(letGo, 5000)
}

function letGo() {
  held?.disconnect()
  held = undefined
  clearTimeout(heldFor)
  for (const act of userActs) window.removeEventListener(act, letGo)
}
onBeforeUnmount(letGo)

/** Unsaved edits of the sections that save on their own. */
const ownEdits = reactive(new Set<string>())
function setOwnEdits(id: string, edited: boolean) {
  if (edited) ownEdits.add(id)
  else ownEdits.delete(id)
}

/** Which sections have unsaved edits: on a phone they are out of sight. */
const unsaved = computed<ReadonlySet<string>>(() => {
  const { timer, display, auctionTypes, wheel, bids } = draft.value
  const saved = store.settings
  const parts: [string, unknown, unknown][] = [
    ['timer', timer, saved.timer],
    ['display', display, saved.display],
    ['types', auctionTypes, saved.auctionTypes],
    ['wheel', wheel, saved.wheel],
    ['bids', bids, saved.bids],
  ]
  return new Set([
    ...ownEdits,
    ...parts
      .filter(([, mine, theirs]) => JSON.stringify(mine) !== JSON.stringify(theirs))
      .map(([id]) => id),
  ])
})

/** The section a field that cannot be saved is in (the names given to `valid`). */
function sectionOf(field: string | undefined): string {
  if (field === 'auctionTypes') return 'types'
  return field === 'wheel' ? 'wheel' : 'timer'
}

const lotSortOptions = computed(() => [
  { value: 'amount', label: t('settings.display.lotSortAmount') },
  { value: 'number', label: t('settings.display.lotSortNumber') },
])
const queueSortOptions = computed(() => [
  { value: 'oldest', label: t('queue.sortOldest') },
  { value: 'newest', label: t('queue.sortNewest') },
  { value: 'lowest', label: t('queue.sortLowest') },
  { value: 'highest', label: t('queue.sortHighest') },
])

const extendRules = computed(() => [
  { key: 'extendOnNewLot' as const, label: t('settings.timer.extendNewLot') },
  { key: 'extendOnLeaderChange' as const, label: t('settings.timer.extendLeader') },
  { key: 'extendOnBid' as const, label: t('settings.timer.extendBid') },
])

async function save() {
  if (invalid.size > 0) {
    // On a phone the field may be in a section that is not open.
    const at = [...invalid].map(sectionOf)
    if (phone.value && !at.includes(section.value ?? '')) open(at[0]!)
    toast.show({ message: t('settings.fixErrors'), tone: 'danger' })
    return
  }
  try {
    // The draft keeps the version it was edited from: if another tab saved meanwhile (and the
    // user did not choose "Keep my changes"), the server refuses it with 409.
    await store.save(draft.value)
    replaceDraft(store.settings)
    remoteChanged.value = false
    toast.show({ message: t('settings.saved'), tone: 'success' })
  } catch (error) {
    if (error instanceof SettingsConflictError) {
      // Another tab saved first (the store now holds its version): keep the user's edits and let
      // them choose, as when the change arrives over the socket (QA BUG-C).
      remoteChanged.value = JSON.stringify(draft.value) !== JSON.stringify(store.settings)
      toast.show({ message: t('settings.conflictKept'), tone: 'danger', duration: 10000 })
    } else {
      toast.show({ message: commandErrorMessage(error, t, undefined, fmt.num), tone: 'danger' })
    }
  }
}

function discard() {
  replaceDraft(store.settings)
  remoteChanged.value = false
}

function reload() {
  void store.load().catch(() => {})
}

/**
 * Settings saved in another tab or browser arrive as a `settings` user message; this page holds
 * the socket open for them (it follows no auction) and refetches after a reconnect, which may
 * have missed one.
 */
let releaseSocket: (() => void) | undefined
let stopOpen: (() => void) | undefined

onMounted(() => {
  reload()
  void loadAIStatus()
  releaseSocket = getRealtimeClient().hold()
  stopOpen = onRealtimeOpen(reload)
})

onBeforeUnmount(() => {
  releaseSocket?.()
  stopOpen?.()
})
</script>

<template>
  <AppShell>
    <div class="settings">
      <ABackLink
        v-if="section"
        :label="t('settings.allSections')"
        data-testid="truncation-check"
        data-test="settings-back"
        @click="toList"
      />
      <header :class="{ 'a-visually-hidden': section }">
        <APageTitle data-testid="truncation-check">{{ t('settings.title') }}</APageTitle>
        <p class="settings__lead">{{ t('settings.lead') }}</p>
      </header>

      <div class="settings__layout">
        <SettingsSections v-if="!phone" :items="toc" />

        <div ref="content" class="settings__content">
          <ABanner v-if="store.status === 'error' && drafting" tone="danger">
            {{ t('settings.loadFailed') }}
            <template #actions>
              <AButton variant="secondary" size="sm" @click="reload">{{
                t('common.retry')
              }}</AButton>
            </template>
          </ABanner>
          <section
            v-if="!settled || (store.status === 'loading' && drafting)"
            class="settings__card settings__loading"
            aria-busy="true"
            :aria-label="t('settings.loading')"
          >
            <ASkeleton v-for="n in 5" :key="n" shape="block" height="44px" />
          </section>

          <!-- Without loaded settings there is nothing to edit: defaults saved as version 0 would
               only be refused. The local sections below stay usable. -->
          <template v-if="settled && store.status === 'ready'">
            <ABanner v-if="remoteChanged" tone="warning" data-test="settings-remote">
              {{ t('settings.remoteChanged') }}
              <template #actions>
                <AButton variant="secondary" size="sm" @click="useTheirs">{{
                  t('settings.useTheirs')
                }}</AButton>
                <AButton variant="ghost" size="sm" @click="keepMine">{{
                  t('settings.keepMine')
                }}</AButton>
              </template>
            </ABanner>

            <section
              v-show="shown('timer')"
              id="timer"
              class="settings__card"
              aria-labelledby="settings-timer"
            >
              <h2 id="settings-timer" class="settings__h2">{{ t('settings.timer.title') }}</h2>
              <SettingRow :title="t('settings.timer.initial')">
                <DurationField
                  v-model="draft.timer.initialMs"
                  :reset-key="resetKey"
                  :label="t('settings.timer.initial')"
                  hide-label
                  :hint="t('settings.timer.initialHint')"
                  :min-ms="second"
                  :max-ms="MaxTimerMs"
                  data-test="settings-initial"
                  @valid="(ok) => valid('initialMs', ok)"
                />
              </SettingRow>
              <SettingRow :title="t('settings.timer.step')">
                <DurationField
                  v-model="draft.timer.stepMs"
                  :reset-key="resetKey"
                  :label="t('settings.timer.step')"
                  hide-label
                  :hint="t('settings.timer.stepHint')"
                  :min-ms="second"
                  :max-ms="60 * minute"
                  data-test="settings-step"
                  @valid="(ok) => valid('stepMs', ok)"
                />
              </SettingRow>
              <!-- What holds for the three rules is said once, above them (DT-20). -->
              <div
                role="group"
                :aria-label="t('settings.timer.extendTitle')"
                aria-describedby="settings-extend"
              >
                <div v-if="wide" class="settings__rules" data-test="settings-extend-hint">
                  <p class="settings__rules-title" aria-hidden="true">
                    {{ t('settings.timer.extendTitle') }}
                  </p>
                  <p id="settings-extend" class="a-text-small">
                    {{ t('settings.timer.extendHint') }}
                  </p>
                </div>
                <SettingRow v-for="rule in extendRules" :key="rule.key">
                  <div class="settings__extend">
                    <ASwitch
                      v-model="draft.timer[rule.key].enabled"
                      :label="rule.label"
                      :description="wide ? undefined : t('settings.timer.extendHint')"
                      :data-test="`settings-${rule.key}`"
                    />
                    <!-- Only for a rule that is on (PG-17); hidden, not removed: a half-typed time stays. -->
                    <div v-show="draft.timer[rule.key].enabled" class="settings__extend-ms">
                      <!-- The field keeps the full name for screen readers; on screen the row title says it. -->
                      <span class="settings__extend-label a-text-small" aria-hidden="true">{{
                        t('settings.timer.extendBy')
                      }}</span>
                      <DurationField
                        v-model="draft.timer[rule.key].ms"
                        :reset-key="resetKey"
                        :label="`${rule.label}: ${t('settings.timer.extendBy')}`"
                        hide-label
                        :min-ms="second"
                        :max-ms="10 * minute"
                        :disabled="!draft.timer[rule.key].enabled"
                        @valid="(ok) => valid(rule.key, ok)"
                      />
                    </div>
                  </div>
                </SettingRow>
              </div>
              <SettingRow :title="t('settings.timer.skipAbove')">
                <DurationField
                  v-model="draft.timer.skipAboveMs"
                  :reset-key="resetKey"
                  :label="t('settings.timer.skipAbove')"
                  hide-label
                  :hint="t('settings.timer.skipAboveHint')"
                  :min-ms="0"
                  :max-ms="MaxTimerMs"
                  @valid="(ok) => valid('skipAboveMs', ok)"
                />
              </SettingRow>
              <SettingRow>
                <ASwitch
                  v-model="draft.timer.showTotalTime"
                  :label="t('settings.timer.showTotal')"
                  :description="t('settings.timer.showTotalHint')"
                />
              </SettingRow>
            </section>

            <section
              v-show="shown('display')"
              id="display"
              class="settings__card"
              aria-labelledby="settings-display"
            >
              <h2 id="settings-display" class="settings__h2">{{ t('settings.display.title') }}</h2>
              <SettingRow>
                <ASwitch
                  v-model="draft.display.showChances"
                  :label="t('settings.display.showChances')"
                  :description="t('settings.display.showChancesHint')"
                  data-test="settings-show-chances"
                />
              </SettingRow>
              <SettingRow>
                <ASwitch
                  v-model="draft.display.hideAmounts"
                  :label="t('settings.display.hideAmounts')"
                  :description="t('settings.display.hideAmountsHint')"
                />
              </SettingRow>
              <SettingRow>
                <ASwitch
                  v-model="draft.display.pinning"
                  :label="t('settings.display.pinning')"
                  :description="t('settings.display.pinningHint')"
                  data-test="settings-pinning"
                />
              </SettingRow>
              <SettingRow :title="t('settings.display.lotSort')">
                <ASelect
                  v-model="draft.display.lotSort"
                  :label="t('settings.display.lotSort')"
                  hide-label
                  :options="lotSortOptions"
                  size="sm"
                />
              </SettingRow>
              <SettingRow :title="t('settings.display.queueSort')">
                <ASelect
                  v-model="draft.display.queueSort"
                  :label="t('settings.display.queueSort')"
                  hide-label
                  :options="queueSortOptions"
                  size="sm"
                />
              </SettingRow>
            </section>

            <section
              v-show="shown('types')"
              id="types"
              class="settings__card"
              aria-labelledby="settings-types"
            >
              <h2 id="settings-types" class="settings__h2">
                {{ t('auctionTypesSettings.title') }}
              </h2>
              <AuctionTypesSection
                v-model="draft.auctionTypes"
                @valid="(ok) => valid('auctionTypes', ok)"
              />
            </section>

            <section
              v-show="shown('wheel')"
              id="wheel"
              class="settings__card"
              aria-labelledby="settings-wheel"
            >
              <h2 id="settings-wheel" class="settings__h2">{{ t('wheelSettings.title') }}</h2>
              <WheelSection
                v-model="draft.wheel"
                :reset-key="resetKey"
                @valid="(ok) => valid('wheel', ok)"
              />
            </section>

            <section
              v-show="shown('bids')"
              id="bids"
              class="settings__card"
              aria-labelledby="settings-bids"
            >
              <h2 id="settings-bids" class="settings__h2">{{ t('bidsSettings.title') }}</h2>
              <BidsSection v-model="draft.bids" />
            </section>

            <div
              v-if="dirty"
              class="settings__savebar"
              role="region"
              :aria-label="t('settings.unsaved')"
            >
              <p>{{ t('settings.unsaved') }}</p>
              <AButtonRow stack align="end">
                <AButton variant="ghost" :disabled="store.saving" @click="discard">{{
                  t('settings.discard')
                }}</AButton>
                <AButton :loading="store.saving" data-test="settings-save" @click="save">{{
                  t('settings.save')
                }}</AButton>
              </AButtonRow>
            </div>
          </template>

          <!-- Not part of the settings draft: the connection and rewards save on their own. -->
          <template v-if="settled">
            <SettingsList v-if="listed" :items="phoneList" :unsaved="unsaved" />
            <section
              v-show="shown('twitch')"
              id="twitch"
              class="settings__card"
              aria-labelledby="settings-twitch"
            >
              <h2 id="settings-twitch" class="settings__h2">{{ t('integrations.title') }}</h2>
              <TwitchConnectCard />
              <div v-if="integrations.connected" class="settings__rewards">
                <RewardsEditor @dirty="(edited) => setOwnEdits('twitch', edited)" />
              </div>
            </section>

            <AISection
              v-if="aiStatus?.available"
              v-show="shown('ai')"
              :status="aiStatus"
              @dirty="(edited) => setOwnEdits('ai', edited)"
            />

            <ModeratorsSection v-show="shown('moderators')" />

            <PublicPageSection v-show="shown('public')" />

            <section
              v-show="shown('appearance')"
              id="appearance"
              class="settings__card"
              aria-labelledby="settings-appearance"
            >
              <h2 id="settings-appearance" class="settings__h2">{{ t('appearance.title') }}</h2>
              <AppearanceSection />
            </section>

            <section
              v-show="shown('hotkeys')"
              id="hotkeys"
              class="settings__card"
              aria-labelledby="settings-hotkeys"
            >
              <h2 id="settings-hotkeys" class="settings__h2">{{ t('hotkeys.title') }}</h2>
              <HotkeysSection />
            </section>

            <section
              v-show="shown('account')"
              id="account"
              class="settings__card"
              aria-labelledby="settings-account"
            >
              <h2 id="settings-account" class="settings__h2">{{ t('accountSettings.title') }}</h2>
              <p>
                {{
                  t('accountSettings.signedInAs', {
                    name: auth.me?.user.displayName ?? '',
                    handle: auth.me?.streamer?.handle ?? '',
                  })
                }}
              </p>
              <RouterLink to="/account" class="settings__link">{{
                t('accountSettings.manage')
              }}</RouterLink>
            </section>
          </template>
        </div>
      </div>
    </div>
  </AppShell>
</template>

<style scoped>
.settings {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}

.settings__loading {
  gap: var(--space-4);
}

.settings__lead {
  margin-top: var(--space-1);
  color: var(--color-text-2);
}

.settings__layout {
  display: flex;
  align-items: flex-start;
  gap: var(--space-5);
}

.settings__content {
  display: flex;
  flex: 1 1 560px;
  flex-direction: column;
  gap: var(--space-4);
  min-width: 0;
  /* Rows of 720 px inside the cards: a switch further off is hard to match with its words. */
  max-width: calc(720px + 2 * var(--space-6));
}

.settings__card {
  display: flex;
  flex-direction: column;
  padding: var(--space-5) var(--space-6);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
  scroll-margin-top: var(--space-5);
}

.settings__h2 {
  padding-bottom: var(--space-3);
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-medium);
}

.settings__rewards {
  margin-top: var(--space-5);
  padding-top: var(--space-4);
  border-top: var(--border-width) solid var(--color-border);
}

.settings__link {
  display: inline-flex;
  align-items: center;
  align-self: flex-start;
  min-height: var(--touch-target-min);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}

/* The three rules stand under their heading, without lines between them. */
.settings__rules {
  padding-top: var(--space-4);
  border-top: var(--border-width) solid var(--color-border);
}

.settings__rules ~ .setting-row {
  padding-block: var(--space-2);
  border-top: 0;
}

.settings__rules ~ .setting-row:last-child {
  padding-bottom: var(--space-4);
}

.settings__rules-title {
  font-weight: var(--font-weight-medium);
}

.settings__extend {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: var(--space-3) var(--space-6);
}

.settings__extend > :first-child {
  flex: 1 1 280px;
}

.settings__extend-ms {
  display: flex;
  flex: 0 1 300px;
  flex-direction: column;
  gap: var(--space-1-5);
}

.settings__savebar {
  /* Below every section, so that it sticks to the bottom whichever of them is open. */
  order: 1;
  position: sticky;
  /* Above the phone's navigation bar (AppShell). */
  bottom: calc(var(--shell-bar-height, 0px) + var(--space-4));
  z-index: var(--z-sticky);
  display: flex;
  align-items: center;
  gap: var(--space-2) var(--space-3);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-banner);
  border: 1px solid var(--color-accent);
  background: var(--color-surface);
  box-shadow: var(--shadow-2);
}

.settings__savebar p,
.settings__savebar .a-button-row {
  flex: 1 1 0;
}

/* Too narrow for the section links beside the content (the 72 px rail counts too): they become a
   row on top, which the sections must clear when a link jumps to them. */
@media (max-width: 920px) {
  .settings__layout {
    flex-direction: column;
    align-items: stretch;
    gap: var(--space-3);
  }

  .settings__content {
    flex: none;
    max-width: none;
  }

  .settings__card {
    scroll-margin-top: calc(var(--touch-target-min) + 2 * var(--space-2) + var(--space-2));
  }
}

@media (max-width: 640px) {
  .settings__card {
    padding: var(--space-4);
  }

  .settings__savebar {
    flex-direction: column;
    align-items: stretch;
  }

  .settings__savebar .a-button-row {
    flex: none;
  }
}
</style>
