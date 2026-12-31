<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'

import {
  FeatureAI,
  FeatureAIAutoRefund,
  ImportSteam,
  ImportWikidata,
  type AdminFeature,
  type AdminFeatureChange,
  type AdminFeatures,
  type AdminImport,
} from '@/shared/api/generated/dto'
import {
  ABadge,
  ABanner,
  AButton,
  ACard,
  AModal,
  AProgress,
  ASpinner,
  ASwitch,
  type Tone,
} from '@/shared/ui'

import { adminApi } from '../api'
import { dateTime, errorText, number, usd } from '../format'

/**
 * Features (M6): the operator's switches for AI, today's spending, and the title imports, which
 * only ever start here. Every write answers with the whole state.
 */
const pollMs = 4000

const data = shallowRef<AdminFeatures>()
const error = ref('')
/** The switch or import with a request in flight. */
const busy = ref('')

/** Counts writes: a poll that was out while something changed must not bring the old state back. */
let writes = 0
let timer: ReturnType<typeof setTimeout> | undefined
let gone = false

const importing = computed(() => (data.value?.imports ?? []).some(active))

function active(item: AdminImport): boolean {
  return item.state === 'queued' || item.state === 'running'
}

/** The next poll: only while an import moves and someone is looking. */
function schedule() {
  clearTimeout(timer)
  if (gone || !importing.value || document.visibilityState === 'hidden') return
  timer = setTimeout(() => void load(), pollMs)
}

async function load() {
  const before = writes
  try {
    const next = await adminApi.get<AdminFeatures>('/features')
    if (before === writes) data.value = next
    error.value = ''
  } catch (e) {
    error.value = errorText(e)
  } finally {
    schedule()
  }
}

async function write(key: string, send: () => Promise<AdminFeatures | undefined>) {
  if (busy.value) return
  busy.value = key
  writes += 1
  error.value = ''
  try {
    const next = await send()
    writes += 1
    if (next) data.value = next
    else await load()
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = ''
    schedule()
  }
}

function onVisibility() {
  if (document.visibilityState === 'hidden') clearTimeout(timer)
  else if (importing.value) void load()
}

onMounted(() => {
  void load()
  document.addEventListener('visibilitychange', onVisibility)
})
onBeforeUnmount(() => {
  gone = true
  clearTimeout(timer)
  document.removeEventListener('visibilitychange', onVisibility)
})

// ── Switches ──
const switches = [
  {
    name: FeatureAI,
    label: 'AI checks',
    text: 'Bids are checked for every streamer who has the plan and turned AI on. Off hides everything about AI.',
  },
  {
    name: FeatureAIAutoRefund,
    label: 'Automatic refunds by AI',
    text: 'Streamers may let AI refund bids that clearly break their rules. Off: a person confirms every refund.',
  },
]

function featureOf(name: string): AdminFeature {
  return data.value?.features.find((f) => f.name === name) ?? { name, on: false }
}

function changed(feature: AdminFeature): string {
  if (!feature.changedAt) return 'Never changed.'
  const by = feature.changedBy ? ` by ${feature.changedBy}` : ''
  return `Turned ${feature.on ? 'on' : 'off'} ${dateTime(feature.changedAt)}${by}.`
}

function setFeature(name: string, on: boolean) {
  const body: AdminFeatureChange = { on }
  void write(name, () => adminApi.put(`/features/${encodeURIComponent(name)}`, body))
}

// ── Providers and spending ──
const providerNames: Record<string, string> = { anthropic: 'Claude (Anthropic)', openai: 'OpenAI' }
const providers = computed(() =>
  (data.value?.providers ?? []).map((id, i) => ({
    id,
    name: providerNames[id] ?? id,
    role: i === 0 ? 'asked first' : 'backup',
  })),
)
const spending = computed(() => {
  const spent = data.value?.spentTodayMicros ?? 0
  const cap = data.value?.dailyCapMicros ?? 0
  return { spent, cap, text: `${usd(spent)} of ${usd(cap)}`, full: spent >= cap }
})

// ── Title imports ──
const sources: Record<string, { name: string; setting: string; text: string }> = {
  [ImportWikidata]: {
    name: 'Wikidata',
    setting: 'CATALOG_CONTACT_URL',
    text: 'Games, films, series and anime with their links.',
  },
  [ImportSteam]: {
    name: 'Steam',
    setting: 'STEAM_API_KEY',
    text: 'Steam games that Wikidata does not have.',
  },
}
const states: Record<string, { text: string; tone: Tone }> = {
  idle: { text: 'Not running', tone: 'neutral' },
  queued: { text: 'Waiting to start', tone: 'info' },
  running: { text: 'Running', tone: 'info' },
  stopped: { text: 'Stopped, not finished', tone: 'warning' },
}
const imports = computed(() =>
  (data.value?.imports ?? []).map((item) => ({
    ...item,
    ...(sources[item.source] ?? { name: item.source, setting: '', text: '' }),
    status: states[item.state] ?? { text: item.state, tone: 'neutral' as const },
    active: active(item),
    progress: item.total
      ? `${number(item.done)} of ${number(item.total)} titles read`
      : `${number(item.done)} titles read`,
  })),
)

/** The Wikidata import is long and large: it asks first. */
const confirming = ref(false)

function start(source: string) {
  if (source === ImportWikidata) confirming.value = true
  else runImport(source, 'start')
}

function confirmStart() {
  confirming.value = false
  runImport(ImportWikidata, 'start')
}

function runImport(source: string, action: 'start' | 'stop') {
  void write(source, () => adminApi.post(`/imports/${encodeURIComponent(source)}/${action}`))
}
</script>

<template>
  <section class="features">
    <h1 data-testid="truncation-check">Features</h1>
    <ABanner v-if="error" tone="danger">
      {{ error }}
      <template v-if="!data" #actions>
        <AButton variant="secondary" size="sm" @click="load">Try again</AButton>
      </template>
    </ABanner>
    <ASpinner v-if="!data && !error" label="Loading" />

    <template v-if="data">
      <ACard>
        <h2>AI</h2>
        <ABanner
          v-if="providers.length === 0"
          tone="warning"
          icon="alert-triangle"
          compact
          data-test="no-provider"
        >
          No AI provider has a key, so AI checks stay hidden even when switched on. Set
          ANTHROPIC_API_KEY or OPENAI_API_KEY on the server.
        </ABanner>
        <div v-for="item in switches" :key="item.name" class="features__row">
          <ASwitch
            :model-value="featureOf(item.name).on"
            :label="item.label"
            :description="item.text"
            :disabled="busy !== ''"
            :data-test="`feature-${item.name}`"
            @update:model-value="(on: boolean) => setFeature(item.name, on)"
          />
          <p class="features__muted" :data-test="`changed-${item.name}`">
            {{ changed(featureOf(item.name)) }}
          </p>
        </div>
        <div v-if="providers.length" class="features__row">
          <h3>Providers</h3>
          <ul class="features__list" data-test="providers">
            <li v-for="p in providers" :key="p.id">
              {{ p.name }} <span class="features__muted">({{ p.role }})</span>
            </li>
          </ul>
        </div>
        <div class="features__row">
          <h3>Spent today (UTC)</h3>
          <p class="a-num" data-test="spending">{{ spending.text }}</p>
          <AProgress
            :value="spending.spent"
            :max="Math.max(spending.cap, 1)"
            label="Spent today"
            :value-text="spending.text"
            :tone="spending.full ? 'warning' : 'accent'"
          />
          <p v-if="spending.full" class="features__muted">
            The daily limit is reached: AI checks pause until midnight UTC.
          </p>
        </div>
      </ACard>

      <ACard>
        <h2>Title imports</h2>
        <p class="features__muted">
          AI checks look titles up in our own copy. Nothing is imported until you start it.
        </p>
        <article
          v-for="item in imports"
          :key="item.source"
          class="features__row"
          :data-test="`import-${item.source}`"
        >
          <div class="features__head">
            <h3>{{ item.name }}</h3>
            <ABadge :tone="item.status.tone" data-test="import-state">{{
              item.status.text
            }}</ABadge>
          </div>
          <p class="features__muted">{{ item.text }}</p>
          <p v-if="!item.ready" class="features__missing" data-test="import-missing">
            Not ready: {{ item.setting }} is not set on the server.
          </p>
          <template v-if="item.active || item.state === 'stopped'">
            <p class="a-num" data-test="import-progress">{{ item.progress }}</p>
            <AProgress
              v-if="item.total > 0"
              :value="item.done"
              :max="item.total"
              :label="`${item.name} import`"
              :value-text="item.progress"
            />
          </template>
          <p class="features__muted a-num" data-test="import-facts">
            {{ number(item.titles) }} titles in the catalogue. Last finished:
            {{ item.finishedAt ? dateTime(item.finishedAt) : 'never' }}.
          </p>
          <AButton
            v-if="item.active"
            class="features__action"
            variant="secondary"
            :loading="busy === item.source"
            :disabled="busy !== '' && busy !== item.source"
            :aria-label="`Stop the ${item.name} import`"
            data-test="import-stop"
            @click="runImport(item.source, 'stop')"
            >Stop</AButton
          >
          <AButton
            v-else
            class="features__action"
            variant="secondary"
            :loading="busy === item.source"
            :disabled="!item.ready || (busy !== '' && busy !== item.source)"
            :aria-label="`${item.state === 'stopped' ? 'Continue' : 'Start'} the ${item.name} import`"
            data-test="import-start"
            @click="start(item.source)"
            >{{ item.state === 'stopped' ? 'Continue' : 'Start' }}</AButton
          >
        </article>
      </ACard>
    </template>

    <AModal
      v-model:open="confirming"
      title="Start the Wikidata import?"
      description="It runs for one to three hours and takes about 550 MB in the database. You can stop it and continue later."
      size="sm"
    >
      <template #footer>
        <AButton variant="ghost" @click="confirming = false">Cancel</AButton>
        <AButton data-test="import-confirm" @click="confirmStart">Start import</AButton>
      </template>
    </AModal>
  </section>
</template>

<style scoped>
.features {
  display: grid;
  gap: var(--space-4);
}

.features__row {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: var(--space-2);
  padding-top: var(--space-4);
}

.features__row + .features__row {
  margin-top: var(--space-4);
  border-top: var(--border-width) solid var(--color-border);
}

.features__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}

.features__muted {
  color: var(--color-text-2);
  overflow-wrap: anywhere;
}

.features__missing {
  color: var(--color-warning);
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.features__list {
  margin: 0;
  padding: 0;
  list-style: none;
}

.features__action {
  justify-self: start;
}
</style>
