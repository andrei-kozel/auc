<script setup lang="ts">
import { nextTick, onMounted, ref, watch } from 'vue'
import {
  AAvatar,
  AAvatarGroup,
  ABackLink,
  ABadge,
  ABanner,
  AButton,
  AButtonRow,
  ACard,
  ACheckbox,
  AChip,
  AEmptyState,
  AIcon,
  AIconButton,
  AInput,
  AMenu,
  AModal,
  APageTitle,
  APopover,
  AProgress,
  AScore,
  ASegmented,
  ASelect,
  ASkeleton,
  ASlider,
  ASourceBadge,
  AStatusPill,
  AStepper,
  ASwitch,
  ATable,
  ATabs,
  ATd,
  ATextarea,
  ATh,
  ATimer,
  AToast,
  ATooltip,
  ATr,
  iconNames,
  useToast,
  type MenuItem,
} from '@/shared/ui'
import {
  breakpoints,
  colorTokens,
  durations,
  lotTypes,
  radii,
  shadows,
  spacing,
  statusTones,
  typeRoles,
  wheelSlots,
  type Palette,
  type Theme,
} from '@/shared/ui/tokens'

const props = defineProps<{ theme: Theme; palette: Palette; portal: string }>()

/* ── Token values, read from this scope ── */
const root = ref<HTMLElement>()
const values = ref<Record<string, string>>({})

async function readValues() {
  await nextTick()
  if (!root.value) return
  const style = getComputedStyle(root.value)
  const names = [
    ...colorTokens.map((t) => t.name),
    ...statusTones.flatMap((t) => [`--color-${t}`, `--color-${t}-soft`]),
    ...durations.map((d) => `--duration-${d}`),
  ]
  values.value = Object.fromEntries(names.map((n) => [n, style.getPropertyValue(n).trim()]))
}

onMounted(readValues)
watch(() => props.palette, readValues)

/* ── Component state ── */
const menuItems: MenuItem[] = [
  { id: 'split', label: 'Split', icon: 'split' },
  { id: 'delete', label: 'Delete', icon: 'trash', danger: true },
]
const name = ref('Friday games night')
const amount = ref('−50')
const search = ref('')
const message = ref('silksong when??? 500 on it')
const lotType = ref<string | undefined>('games')
const rate = ref(100)
const checked = ref(true)
const unchecked = ref(false)
const screenHidden = ref(false)
const autoAdd = ref(true)
const showAmounts = ref(false)
const weight = ref(7)
const format = ref<'normal' | 'dropout' | 'battle'>('normal')
const tab = ref<'games' | 'movies' | 'anime'>('games')
const filterGames = ref(true)
const modalOpen = ref(false)
const sheetOpen = ref(false)
const popoverOpen = ref(false)
const loading = ref(false)
const sort = ref<'ascending' | 'descending'>('descending')

const { show } = useToast()

function fakeSave() {
  loading.value = true
  setTimeout(() => (loading.value = false), 1500)
}

const typeOptions = [
  { value: 'games', label: 'Games' },
  { value: 'movies', label: 'Movies' },
  { value: 'series', label: 'Series' },
  { value: 'anime', label: 'Anime', disabled: true },
]

const lots = [
  { n: 7, name: 'Elden Ring', type: 'games' as const, total: 9000, chance: 18.4, leader: true },
  { n: 12, name: 'Frieren', type: 'anime' as const, total: 6400, chance: 13.1, flash: true },
  { n: 3, name: 'Dune: Part Two', type: 'movies' as const, total: 4100, chance: 8.4 },
]

const contributors = [
  { nick: 'night_owl_ru', amt: '4 500' },
  { nick: 'kira_m', amt: '2 000' },
  { nick: 'harry_du_bois', amt: '1 500' },
]

const mods = [
  { name: 'Carlic Bot', tone: 'accent' as const },
  { name: 'mod_anna', tone: 'info' as const },
  { name: 'mod_kirill' },
  { name: 'helper_1' },
  { name: 'helper_2' },
]
</script>

<template>
  <div ref="root" class="sc">
    <h2 class="a-text-h1">{{ theme === 'dark' ? 'Dark' : 'Light' }} · {{ palette }}</h2>

    <!-- ═══ Tokens ═══ -->
    <section class="sc__section" aria-label="Colour tokens">
      <h3 class="a-text-h2">Colour</h3>
      <div class="sc__swatches">
        <div v-for="t in colorTokens" :key="t.name" class="sc__swatch">
          <span class="sc__chip" :style="{ background: `var(${t.name})` }" />
          <strong>{{ t.label }}</strong>
          <code>{{ t.name }}</code>
          <span class="a-num sc__muted">{{ values[t.name] }}</span>
        </div>
      </div>
      <div class="sc__swatches">
        <div v-for="t in statusTones" :key="t" class="sc__swatch">
          <span class="sc__pair">
            <span class="sc__chip" :style="{ background: `var(--color-${t})` }" />
            <span class="sc__chip" :style="{ background: `var(--color-${t}-soft)` }" />
          </span>
          <strong>{{ t }}</strong>
          <code>--color-{{ t }}(-soft)</code>
        </div>
      </div>
      <div class="sc__row">
        <AChip v-for="t in lotTypes" :key="t" :type="t">{{ t }}</AChip>
      </div>
      <div class="sc__row">
        <span
          v-for="n in wheelSlots"
          :key="n"
          class="sc__wheel"
          :style="{ background: `var(--color-wheel-${n})`, color: `var(--color-on-wheel-${n})` }"
          >wheel {{ n }}</span
        >
      </div>
    </section>

    <section class="sc__section" aria-label="Typography">
      <h3 class="a-text-h2">Type</h3>
      <p class="sc__muted">
        Outfit for display and numbers on stream · DM Sans for UI · tabular figures wherever a
        number changes.
      </p>
      <div v-for="r in typeRoles" :key="r.cls" class="sc__type">
        <span class="sc__muted sc__type-label">{{ r.label }}</span>
        <span :class="r.cls">{{ r.sample }}</span>
      </div>
    </section>

    <section class="sc__section" aria-label="Spacing, radius, elevation, motion">
      <h3 class="a-text-h2">Spacing · 4 px base</h3>
      <div v-for="s in spacing" :key="s" class="sc__space">
        <code>--space-{{ s }}</code>
        <span class="sc__bar" :style="{ width: `var(--space-${s})` }" />
      </div>

      <h3 class="a-text-h2">Radius</h3>
      <div class="sc__radii">
        <div v-for="r in radii" :key="r" class="sc__radius">
          <span :style="{ borderRadius: `var(--radius-${r})` }" />
          <code>{{ r }}</code>
        </div>
      </div>

      <h3 class="a-text-h2">Elevation</h3>
      <div class="sc__row">
        <div class="sc__elev sc__elev--flat">flat · surface-2</div>
        <div v-for="s in shadows" :key="s" class="sc__elev" :style="{ boxShadow: `var(--${s})` }">
          {{ s }}
        </div>
      </div>

      <h3 class="a-text-h2">Motion</h3>
      <p class="sc__muted">Durations collapse to 0 with prefers-reduced-motion. Hover the boxes.</p>
      <div class="sc__row">
        <div
          v-for="d in durations.slice(0, 3)"
          :key="d"
          class="sc__motion"
          :style="{ transitionDuration: `var(--duration-${d})` }"
        >
          {{ d }} · {{ values[`--duration-${d}`] }}
        </div>
      </div>

      <h3 class="a-text-h2">Breakpoints</h3>
      <p class="a-num sc__muted">
        <span v-for="(px, k) in breakpoints" :key="k">{{ k }} {{ px }} px · </span>
      </p>
    </section>

    <section class="sc__section" aria-label="Icons">
      <h3 class="a-text-h2">Icons</h3>
      <div class="sc__icons">
        <span v-for="i in iconNames" :key="i" class="sc__icon" :title="i">
          <AIcon :name="i" :size="20" />
          <code>{{ i }}</code>
        </span>
      </div>
    </section>

    <!-- ═══ Components ═══ -->
    <ACard as="section" aria-label="Page top">
      <p class="a-text-label">ABackLink · APageTitle</p>
      <ABackLink label="All auctions" to="/design-system" />
      <APageTitle>Friday games night</APageTitle>
    </ACard>

    <ACard as="section" aria-label="Buttons">
      <p class="a-text-label">AButton</p>
      <div class="sc__row">
        <AButton>Primary</AButton>
        <AButton variant="secondary">Secondary</AButton>
        <AButton variant="ghost">Ghost</AButton>
        <AButton variant="danger" icon-start="trash">Danger</AButton>
        <AButton variant="danger-solid" icon-start="undo">Roll back</AButton>
      </div>
      <div class="sc__row">
        <AButton size="sm" variant="secondary">Small</AButton>
        <AButton icon-start="plus">With icon</AButton>
        <AButton size="lg" icon-start="pause">Pause</AButton>
        <AButton :loading="loading" @click="fakeSave">{{
          loading ? 'Saving' : 'Click to load'
        }}</AButton>
        <AButton disabled>Disabled</AButton>
      </div>
      <div class="sc__row sc__row--tall">
        <ATooltip :open="true" :width="230">
          <template #default="{ describedBy }">
            <AButton soft-disabled icon-start="lock" :aria-describedby="describedBy">
              Pick winner
            </AButton>
          </template>
          <template #content>
            You need the <strong>Pick winner</strong> permission. Ask the streamer.
          </template>
        </ATooltip>
      </div>

      <p class="a-text-label">AIconButton</p>
      <div class="sc__row">
        <AIconButton icon="plus" label="Add" variant="inverse" />
        <AIconButton icon="bell" label="Notifications" />
        <AIconButton icon="x" label="Close" variant="subtle" size="md" />
        <AIconButton icon="reset" label="Reset timer" variant="ghost" size="xl" />
        <AIconButton icon="pin" label="Pin lot" variant="ghost" size="sm" :pressed="true" />
        <AIconButton icon="lock" label="Lock winning chance" size="sm" disabled />
      </div>

      <p class="a-text-label">AButtonRow · AMenu, in 300 and 180 px</p>
      <div
        v-for="width in [300, 180]"
        :key="width"
        class="sc__rows"
        :style="{ width: `${width}px` }"
      >
        <AButtonRow fill>
          <AButton truncate>To The Lord of the Rings</AButton>
          <AMenu label="More actions" :items="menuItems" :to="portal" />
        </AButtonRow>
        <AButtonRow stack align="end">
          <AButton variant="secondary">Cancel</AButton>
          <AButton>Confirm winner</AButton>
        </AButtonRow>
        <AButtonRow :stack="280">
          <AButton size="sm">Save</AButton>
          <AButton size="sm" variant="secondary">Export</AButton>
          <AButton size="sm" variant="ghost">Cancel</AButton>
        </AButtonRow>
      </div>
    </ACard>

    <ACard as="section" aria-label="Form fields">
      <p class="a-text-label">AInput · ATextarea · ASelect · AStepper</p>
      <AInput v-model="name" label="Auction name" hint="Shown on the public page." />
      <AInput
        v-model="search"
        label="Search lots"
        hide-label
        variant="search"
        type="search"
        icon-start="search"
        placeholder="Search…"
      />
      <AInput v-model="amount" label="Amount" numeric error="Amount must be above 0" />
      <AInput model-value="9 000" label="Amount (no permission)" numeric disabled />
      <ATextarea v-model="message" label="Viewer message" :rows="2" :maxlength="200" show-count />
      <div class="sc__grid2">
        <ASelect v-model="lotType" label="Type" :options="typeOptions" />
        <AStepper
          v-model="rate"
          label="€1 ="
          decrease-label="Fewer points"
          increase-label="More points"
          :min="10"
          :step="10"
          :format="(v) => `${v} pts`"
        />
      </div>
      <div class="sc__grid2">
        <ASelect
          :model-value="undefined"
          label="Type (error)"
          placeholder="Pick a type"
          :options="typeOptions"
          error="Pick a type"
        />
        <AStepper
          :model-value="5"
          label="Disabled"
          decrease-label="Decrease"
          increase-label="Increase"
          disabled
        />
      </div>
    </ACard>

    <ACard as="section" aria-label="Selection controls">
      <p class="a-text-label">ACheckbox · ASwitch · ASlider · ASegmented · ATabs</p>
      <ACheckbox v-model="checked" label="Also undo dependent events" />
      <ACheckbox v-model="unchecked" label="Pause the timer while rolling back" />
      <ACheckbox :model-value="false" indeterminate label="Some lots selected" />
      <ACheckbox :model-value="true" disabled label="Disabled" />
      <ACheckbox v-model="screenHidden" card label="My screen is hidden" />
      <ASwitch v-model="autoAdd" label="Auto-add matching bids" />
      <ASwitch
        v-model="showAmounts"
        label="Show amounts on stream"
        description="Viewers see totals on the public board."
      />
      <ASwitch :model-value="true" disabled label="Disabled (on)" />
      <ASlider
        v-model="weight"
        label="Rule weight"
        :min="1"
        :max="10"
        :format="(v) => `${v} / 10`"
      />
      <ASlider :model-value="3" label="Disabled" :min="1" :max="10" disabled />
      <ASegmented
        v-model="format"
        label="Wheel format"
        block
        :options="[
          { value: 'normal', label: 'Normal' },
          { value: 'dropout', label: 'Dropout' },
          { value: 'battle', label: 'Battle Royale' },
        ]"
      />
      <ATabs
        v-model="tab"
        label="Lot types"
        :tabs="[
          { id: 'games', label: 'Games', count: 12 },
          { id: 'movies', label: 'Movies' },
          { id: 'anime', label: 'Anime' },
        ]"
      >
        <template #games><p class="sc__muted">Games panel</p></template>
        <template #movies><p class="sc__muted">Movies panel</p></template>
        <template #anime><p class="sc__muted">Anime panel</p></template>
      </ATabs>
    </ACard>

    <ACard as="section" aria-label="Badges">
      <p class="a-text-label">Status pill · source badge · AI score · edited badge · chips</p>
      <div class="sc__row">
        <AStatusPill status="active">Active</AStatusPill>
        <AStatusPill status="reconnecting">Reconnecting</AStatusPill>
        <AStatusPill status="error">Error</AStatusPill>
        <AStatusPill status="idle">Not connected</AStatusPill>
        <AStatusPill status="active" size="md">Running</AStatusPill>
      </div>
      <div class="sc__row">
        <ASourceBadge source="twitch" label="Twitch" />
        <ASourceBadge source="donationalerts" label="Donation Alerts" />
        <ASourceBadge source="donatepay" label="DonatePay" />
        <ASourceBadge source="manual" label="Manual" />
      </div>
      <div class="sc__row">
        <AScore :score="9">auto-add</AScore>
        <AScore :score="5">review</AScore>
        <AScore :score="2">reject</AScore>
        <AScore :score="8" size="sm" />
        <AScore :score="5" size="lg" label="AI score 5 of 10, review">review</AScore>
      </div>
      <div class="sc__row">
        <ABadge tone="info" icon="pencil" pulse>edited by mod_anna</ABadge>
        <ABadge tone="accent" variant="solid" numeric>7</ABadge>
        <ABadge tone="warning" size="lg">Helper</ABadge>
        <ABadge tone="info" size="sm" icon="info">sent to manual queue</ABadge>
        <ABadge>Neutral</ABadge>
      </div>
      <div class="sc__row">
        <AChip type="games" :pressed="filterGames" @toggle="filterGames = $event">Games</AChip>
        <AChip numeric remove-label="Remove Hades II">Hades II · 600</AChip>
        <AChip dot-color="var(--color-success)">Listening</AChip>
      </div>
    </ACard>

    <ACard as="section" aria-label="Cards and data">
      <p class="a-text-label">ACard · AAvatar · ASkeleton</p>
      <div class="sc__grid3">
        <ACard variant="flat" radius="inner" padding="sm">flat · surface-2</ACard>
        <ACard variant="outlined" radius="inner" padding="sm">outlined</ACard>
        <ACard radius="inner" padding="sm">raised · shadow-1</ACard>
      </div>
      <div class="sc__row">
        <AAvatar name="Carlic Bot" tone="accent" />
        <AAvatar name="kira_m" size="lg" />
        <AAvatar name="mod_anna" tone="info" size="sm" />
        <AAvatar name="harry_du_bois" tone="neutral" size="xs" />
        <AAvatar name="Broken image" src="/does-not-exist.png" />
        <AAvatarGroup :items="mods" label="5 moderators" />
      </div>
      <div class="sc__skeleton">
        <ASkeleton shape="circle" />
        <div class="sc__stack">
          <ASkeleton width="80%" />
          <ASkeleton width="50%" />
        </div>
        <ASkeleton shape="pill" width="60px" />
      </div>
    </ACard>

    <ACard as="section" aria-label="Feedback">
      <p class="a-text-label">ABanner · AToast · AEmptyState</p>
      <ABanner tone="danger">
        Connection to auc lost. Your edits are kept on this device and sync when you’re back.
        <template #meta>Retrying in 8 s</template>
        <template #actions><AButton size="sm" variant="danger-solid">Retry now</AButton></template>
      </ABanner>
      <ABanner tone="warning">
        Donation Alerts is reconnecting. 2 donations are waiting.
        <template #actions><a href="#">Check integration</a></template>
      </ABanner>
      <ABanner tone="info" compact>AI is unavailable. New bids go to the manual queue.</ABanner>
      <ABanner tone="success" compact>Twitch connected.</ABanner>
      <AToast message="Added 1 500 pts to Elden Ring" action-label="Undo" dismiss-label="Dismiss" />
      <AToast tone="danger" message="mod_anna edited this lot first. Reloaded her version." />
      <div class="sc__row">
        <AButton
          variant="secondary"
          size="sm"
          @click="show({ message: 'Added 1 500 pts to Elden Ring', actionLabel: 'Undo' })"
          >Show toast</AButton
        >
        <AButton
          variant="secondary"
          size="sm"
          @click="show({ message: 'Could not save. Try again.', tone: 'danger' })"
          >Show error toast</AButton
        >
      </div>
      <div class="sc__grid2">
        <ACard variant="outlined" padding="none">
          <AEmptyState
            icon="gavel"
            tone="accent"
            title="No lots yet"
            description="Add the first lot, or start the timer and let bids create them."
            :heading-level="4"
          >
            <AButton>Add a lot</AButton>
            <AButton variant="secondary">Paste a list</AButton>
          </AEmptyState>
        </ACard>
        <ACard variant="outlined" padding="none">
          <AEmptyState
            icon="message"
            title="Queue is clear"
            description="New bids land here as they arrive."
            :heading-level="4"
          >
            <AStatusPill status="active" size="md">Listening on Twitch</AStatusPill>
          </AEmptyState>
        </ACard>
      </div>
    </ACard>

    <ACard as="section" aria-label="Timer and progress">
      <p class="a-text-label">ATimer · AProgress</p>
      <div class="sc__timer">
        <ATimer
          :seconds="767"
          editable
          label="Time left 12 minutes 47 seconds. Click to type a time"
        />
        <AProgress :value="64" label="Time left" value-text="64%" />
      </div>
      <div class="sc__row">
        <ATimer :seconds="3725" size="md" paused />
        <ATimer :seconds="9" size="sm" urgent />
      </div>
      <AProgress :value="30" label="Success" tone="success" size="xs" />
      <AProgress :value="80" label="Warning" tone="warning" size="xs" />
      <AProgress :value="1" :segments="2" label="Setup" value-text="Step 1 of 2" size="xs" />
    </ACard>

    <ACard as="section" aria-label="Table">
      <p class="a-text-label">ATable · ATh · ATr · ATd</p>
      <ATable caption="Lots" hide-caption min-width="520px">
        <thead>
          <tr>
            <ATh width="46px">#</ATh>
            <ATh>Lot</ATh>
            <ATh>Type</ATh>
            <ATh
              align="end"
              :sort="sort"
              @sort="sort = sort === 'descending' ? 'ascending' : 'descending'"
              >Total</ATh
            >
            <ATh align="end">Chance</ATh>
          </tr>
        </thead>
        <tbody>
          <ATr v-for="l in lots" :key="l.n" :highlighted="l.leader" :flash="l.flash">
            <ATd muted numeric align="start">#{{ l.n }}</ATd>
            <ATd>
              <span class="sc__lot">
                <AIcon v-if="l.leader" name="crown" label="Leader" />
                <strong>{{ l.name }}</strong>
              </span>
            </ATd>
            <ATd
              ><AChip :type="l.type">{{ l.type }}</AChip></ATd
            >
            <ATd numeric
              ><strong>{{ l.total.toLocaleString('en-GB') }}</strong></ATd
            >
            <ATd numeric>{{ l.chance }}%</ATd>
          </ATr>
        </tbody>
      </ATable>
    </ACard>

    <ACard as="section" aria-label="Overlays">
      <p class="a-text-label">AModal · APopover · ATooltip</p>
      <div class="sc__row">
        <AButton variant="secondary" icon-start="split" @click="modalOpen = true">
          Open dialog
        </AButton>
        <AButton variant="secondary" icon-start="user" @click="sheetOpen = true">
          Open side sheet
        </AButton>
        <APopover v-model:open="popoverOpen" label="Contributors to Elden Ring" :to="portal">
          <template #trigger="{ toggle, triggerProps }">
            <AButton variant="ghost" size="sm" v-bind="triggerProps" @click="toggle">
              by night_owl_ru +4
            </AButton>
          </template>
          <p class="a-text-label sc__popover-title">5 contributors</p>
          <div v-for="c in contributors" :key="c.nick" class="sc__contrib">
            <AAvatar :name="c.nick" size="xs" decorative />
            <span>{{ c.nick }}</span>
            <strong class="a-num">{{ c.amt }}</strong>
          </div>
        </APopover>
        <ATooltip text="Needs Timer permission" :delay="150">
          <template #default="{ describedBy }">
            <AButton soft-disabled icon-start="pause" :aria-describedby="describedBy">
              Hover me
            </AButton>
          </template>
        </ATooltip>
      </div>
    </ACard>

    <AModal
      v-model:open="modalOpen"
      :to="portal"
      title="Roll back to 21:32?"
      description="This undoes the 5 events after 21:32. The board returns to how it looked then."
      icon="alert-triangle"
      icon-tone="warning"
      close-label="Close"
    >
      <ABanner tone="warning" compact>2 later events depend on these.</ABanner>
      <ACheckbox v-model="checked" label="Also undo dependent events" />
      <template #footer="{ close }">
        <AButton variant="secondary" @click="close">Cancel</AButton>
        <AButton variant="danger-solid" @click="close">Roll back 7 events</AButton>
      </template>
    </AModal>

    <AModal
      v-model:open="sheetOpen"
      :to="portal"
      title="kira_m"
      description="Viewer since Mar 2025 · Twitch"
      placement="end"
      close-label="Close"
    >
      <p class="a-num">160 bids · 41,300 pts spent</p>
    </AModal>
  </div>
</template>

<style scoped>
.sc {
  display: flex;
  flex-direction: column;
  gap: var(--space-6);
}

.sc__rows {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.sc__section {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.sc__muted {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.sc__row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}

.sc__row--tall {
  padding-bottom: 72px;
}

.sc__grid2 {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr));
  gap: var(--space-3);
}

.sc__grid3 {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 140px), 1fr));
  gap: var(--space-3);
}

.sc__swatches {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(120px, 1fr));
  gap: var(--space-2);
}

.sc__swatch {
  display: flex;
  flex-direction: column;
  gap: var(--space-0-5);
  padding: var(--space-2);
  border-radius: var(--radius-inner);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
  font-size: var(--font-size-sm);
}

.sc__swatch code {
  color: var(--color-text-2);
  font-size: var(--font-size-xs);
  word-break: break-all;
}

.sc__chip {
  display: block;
  flex: none;
  height: 48px;
  border-radius: var(--radius-control);
  border: var(--border-width) solid var(--color-border);
}

.sc__pair {
  display: flex;
  gap: var(--space-1);
}

.sc__pair .sc__chip {
  flex: 1;
}

.sc__wheel {
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-control);
  font-weight: var(--font-weight-medium);
}

.sc__type {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--space-4);
  padding: var(--space-2) 0;
  border-bottom: var(--border-width) solid var(--color-border);
  overflow: hidden;
}

.sc__type-label {
  width: 120px;
  flex: none;
}

.sc__space {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
}

.sc__space code {
  width: 90px;
  color: var(--color-text-2);
}

.sc__bar {
  height: 14px;
  border-radius: var(--radius-xs);
  background: var(--color-accent);
}

.sc__radii {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(64px, 1fr));
  gap: var(--space-2-5);
}

.sc__radius {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-1);
  font-size: var(--font-size-xs);
}

.sc__radius span {
  width: 100%;
  aspect-ratio: 1;
  background: var(--color-accent-soft);
  border: var(--border-width-strong) solid var(--color-accent);
}

.sc__elev {
  flex: 1 1 140px;
  display: flex;
  align-items: center;
  justify-content: center;
  height: 72px;
  border-radius: var(--radius-banner);
  background: var(--color-surface);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
}

.sc__elev--flat {
  background: var(--color-surface-2);
}

.sc__motion {
  padding: var(--space-3);
  border-radius: var(--radius-control);
  background: var(--color-surface-2);
  font-size: var(--font-size-sm);
  transition-property: transform, background-color;
  transition-timing-function: var(--ease-standard);
}

.sc__motion:hover {
  transform: translateY(-4px);
  background: var(--color-accent-soft);
}

.sc__icons {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(92px, 1fr));
  gap: var(--space-2);
}

.sc__icon {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-1);
  padding: var(--space-2);
  border-radius: var(--radius-control);
  background: var(--color-surface-2);
}

.sc__icon code {
  font-size: var(--font-size-2xs);
  color: var(--color-text-2);
}

.sc__skeleton {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.sc__stack {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: var(--space-1-5);
}

.sc__timer {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-3);
}

.sc__lot {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  color: var(--color-text);
}

.sc__lot :deep(.a-icon) {
  color: var(--color-accent-fg);
}

.sc__popover-title {
  margin-bottom: var(--space-2);
}

.sc__contrib {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  height: 32px;
  font-size: var(--font-size-md);
}

.sc__contrib span {
  flex: 1;
}
</style>
