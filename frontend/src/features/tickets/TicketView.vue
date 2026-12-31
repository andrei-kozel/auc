<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { AButton, AEmptyState, AIcon, ASkeleton } from '@/shared/ui'
import type { TicketDraw, TicketSlot, WheelTicket } from '@/shared/api/generated/dto'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useFormat } from '@/shared/i18n/format'
import PublicFailureState from '@/features/public/components/PublicFailureState.vue'
import PublicLayout from '@/features/public/components/PublicLayout.vue'
import { publicFailure, type PublicFailure } from '@/features/public/errors'
import { usePageMeta } from '@/features/public/usePageMeta'
import { fetchTicket } from './api'
import { checkTicket } from './verify'

/**
 * `/tickets/:id` (M7-03, m7-wheels-design §4): one draw of the auction wheel, for anyone. Once
 * its number is out, this browser repeats every draw from it and says whether the result matches;
 * nothing here takes the server's word for that.
 */
const props = defineProps<{ id: string }>()

const { t, locale } = useI18n()
const fmt = useFormat()

type Verdict = 'checking' | 'match' | 'differsSeed' | 'differsResult' | 'seedOnly' | 'failed'

const ticket = shallowRef<WheelTicket>()
const status = ref<'loading' | 'ready' | 'error'>('loading')
const failure = ref<PublicFailure>('other')
const failureDetail = ref('')
const verdict = ref<Verdict>()

let request: AbortController | undefined

async function load() {
  request?.abort()
  const mine = new AbortController()
  request = mine
  // Refreshing keeps the ticket on the page.
  if (ticket.value?.id !== props.id) {
    ticket.value = undefined
    status.value = 'loading'
  }
  try {
    const result = await fetchTicket(props.id, mine.signal)
    if (request !== mine) return
    ticket.value = result
    status.value = 'ready'
    await check(result, () => request === mine)
  } catch (error) {
    if (request !== mine || mine.signal.aborted) return
    failure.value = publicFailure(error)
    failureDetail.value = apiErrorMessage(error, t)
    status.value = 'error'
  }
}

async function check(claim: WheelTicket, wanted: () => boolean) {
  verdict.value = claim.seed ? 'checking' : undefined
  if (!claim.seed) return
  let next: Verdict
  try {
    const result = await checkTicket(claim)
    if (!result?.seed) next = 'differsSeed'
    else if (result.result === undefined) next = 'seedOnly'
    else next = result.result ? 'match' : 'differsResult'
  } catch {
    // No WebCrypto (an old browser, or a page without https): not a word about the ticket.
    next = 'failed'
  }
  if (wanted()) verdict.value = next
}

watch(
  () => props.id,
  () => void load(),
  { immediate: true },
)
onBeforeUnmount(() => request?.abort())

/** Only draws that were repeated earn the green check. */
const good = computed(() => verdict.value === 'match')
const bad = computed(() => verdict.value === 'differsSeed' || verdict.value === 'differsResult')
const verdictTitle = computed(() => {
  switch (verdict.value) {
    case 'match':
    case 'seedOnly':
      return t(`ticket.verdict.${verdict.value}`)
    case 'differsSeed':
    case 'differsResult':
      return t('ticket.verdict.differs')
    default:
      return ''
  }
})
const verdictText = computed(() => {
  switch (verdict.value) {
    case 'match':
      return t('ticket.verdict.matchBody')
    case 'seedOnly':
      // Given up or never used: the ticket's state says why there is no result.
      return ticket.value?.state === 'done' ? t('ticket.verdict.notChecked') : ''
    case 'checking':
    case 'failed':
    case 'differsSeed':
    case 'differsResult':
      return t(`ticket.verdict.${verdict.value}`)
    default:
      return ''
  }
})
/** What the state means; a finished draw speaks through the check. */
const about = computed(() => {
  const state = ticket.value?.state
  return state && state !== 'done' ? t(`ticket.about.${state}`) : ''
})

const slots = computed(() => new Map(ticket.value?.draw?.slots.map((slot) => [slot.key, slot])))
/** Weights can be larger than a JavaScript number holds. */
const weightOf = (slot: TicketSlot) => (/^\d+$/.test(slot.weight) ? BigInt(slot.weight) : 0n)
const total = computed(() =>
  (ticket.value?.draw?.slots ?? []).reduce((sum, slot) => sum + weightOf(slot), 0n),
)
const points = (slot: TicketSlot) => new Intl.NumberFormat(locale.value).format(weightOf(slot))
const chance = (slot: TicketSlot) =>
  fmt.pct(total.value > 0n ? Number((weightOf(slot) * 1_000_000n) / total.value) / 10_000 : 0)

const lotNumber = (slot: TicketSlot) => t('ticket.lot', { n: fmt.num(slot.number) })
function lotText(key: string | undefined): string {
  const slot = key === undefined ? undefined : slots.value.get(key)
  if (!slot) return '—'
  return slot.name ? `${slot.name} · ${lotNumber(slot)}` : lotNumber(slot)
}
const formatText = (draw: TicketDraw) =>
  t(`ticket.formats.${draw.format}`, { n: fmt.num(draw.group ?? 2) })

const canOpenAuction = computed(() => !!ticket.value?.handle && !!ticket.value.auction)

usePageMeta({
  title: () => (ticket.value ? t('ticket.pageTitle', { n: fmt.num(ticket.value.n) }) : ''),
  noindex: () => true,
})
</script>

<template>
  <PublicLayout :handle="ticket?.handle">
    <section v-if="status === 'loading'" class="card" aria-busy="true" role="status">
      <span class="a-visually-hidden">{{ t('ticket.loading') }}</span>
      <ASkeleton shape="text" width="50%" height="32px" />
      <ASkeleton v-for="n in 3" :key="n" shape="block" height="52px" />
    </section>

    <AEmptyState
      v-else-if="status === 'error' && failure === 'notFound'"
      icon="search"
      :title="t('ticket.notFoundTitle')"
      :description="t('ticket.notFound')"
      data-test="ticket-not-found"
    />
    <PublicFailureState
      v-else-if="status === 'error'"
      :failure="failure"
      :detail="failureDetail"
      @retry="load"
    />

    <template v-else-if="ticket">
      <header class="card">
        <div class="head">
          <h1 class="head__title a-num" data-testid="truncation-check">
            {{ t('ticket.title', { n: fmt.num(ticket.n) }) }}
          </h1>
          <span class="head__state" data-test="ticket-state">{{
            t(`ticket.states.${ticket.state}`)
          }}</span>
        </div>
        <p class="note">
          {{ t('ticket.lead') }} {{ t('ticket.created', { date: fmt.dateTime(ticket.createdAt) }) }}
        </p>
        <p v-if="about" data-test="ticket-about">{{ about }}</p>

        <div
          v-if="verdict"
          class="verdict"
          :class="{ 'verdict--good': good, 'verdict--bad': bad }"
          role="status"
          data-test="ticket-verdict"
        >
          <AIcon v-if="good" name="check" :size="24" />
          <AIcon v-else-if="bad" name="alert-triangle" :size="24" />
          <div>
            <p v-if="verdictTitle" class="verdict__title">{{ verdictTitle }}</p>
            <p v-if="verdictText">{{ verdictText }}</p>
          </div>
        </div>

        <div v-if="canOpenAuction || !ticket.seed" class="head__actions">
          <AButton
            v-if="!ticket.seed && ticket.state !== 'unused'"
            variant="secondary"
            icon-start="refresh"
            data-test="ticket-refresh"
            @click="load"
          >
            {{ t('ticket.refresh') }}
          </AButton>
          <RouterLink
            v-if="canOpenAuction"
            :to="`/@${ticket.handle}/auctions/${ticket.auction}`"
            class="link"
            data-test="ticket-auction"
          >
            {{ t('ticket.auctionLink') }}
            <AIcon name="arrow-right" :size="16" />
          </RouterLink>
        </div>
      </header>

      <section class="card" aria-labelledby="ticket-meaning">
        <h2 id="ticket-meaning" class="card__title">{{ t('ticket.meaningTitle') }}</h2>
        <p class="meaning" data-test="ticket-meaning">{{ t('ticket.meaning') }}</p>
        <dl class="facts">
          <div class="facts__wide">
            <dt>{{ t('ticket.fingerprint') }}</dt>
            <dd class="code" data-test="ticket-hash">{{ ticket.hash }}</dd>
          </div>
          <div class="facts__wide">
            <dt>{{ t('ticket.seed') }}</dt>
            <dd :class="{ code: ticket.seed }" data-test="ticket-seed">
              {{ ticket.seed ?? t('ticket.seedSecret') }}
            </dd>
          </div>
          <template v-if="ticket.draw">
            <div>
              <dt>{{ t('ticket.format') }}</dt>
              <dd data-test="ticket-format">{{ formatText(ticket.draw) }}</dd>
            </div>
            <div v-if="ticket.draw.format !== 'normal' && ticket.draw.show">
              <dt>{{ t('ticket.show') }}</dt>
              <dd class="a-num">{{ fmt.num(ticket.draw.show) }}</dd>
            </div>
            <div v-if="ticket.draw.winner">
              <dt>{{ t('ticket.winner') }}</dt>
              <dd class="facts__winner" data-test="ticket-winner">
                {{ lotText(ticket.draw.winner) }}
              </dd>
            </div>
          </template>
        </dl>
      </section>

      <section v-if="ticket.draw" class="card" aria-labelledby="ticket-lots">
        <h2 id="ticket-lots" class="card__title">{{ t('ticket.lotsTitle') }}</h2>
        <ul class="lots" data-test="ticket-lots">
          <li
            v-for="slot in ticket.draw.slots"
            :key="slot.key"
            class="lot"
            :class="{ 'lot--won': slot.key === ticket.draw.winner }"
          >
            <span class="lot__name">
              <span class="lot__number a-num">{{ lotNumber(slot) }}</span>
              {{ slot.name }}
              <span v-if="slot.key === ticket.draw.winner" class="lot__won">{{
                t('ticket.winner')
              }}</span>
            </span>
            <span class="lot__numbers a-num">
              {{ t('ticket.points', { amount: points(slot) }) }} ·
              {{ t('ticket.chance', { chance: chance(slot) }) }}
            </span>
          </li>
        </ul>
      </section>

      <section
        v-if="ticket.draw && ticket.draw.out.length > 0"
        class="card"
        aria-labelledby="ticket-out"
      >
        <h2 id="ticket-out" class="card__title">{{ t('ticket.outTitle') }}</h2>
        <p v-if="ticket.draw.winner" class="note">{{ t('ticket.outHint') }}</p>
        <ol class="out" data-test="ticket-out">
          <li v-for="key in ticket.draw.out" :key="key">{{ lotText(key) }}</li>
        </ol>
      </section>

      <section class="card" aria-labelledby="ticket-all">
        <h2 id="ticket-all" class="card__title">{{ t('ticket.allTitle') }}</h2>
        <p class="note">{{ t('ticket.allHint') }}</p>
        <ul class="all" data-test="ticket-all">
          <li v-for="other in ticket.tickets" :key="other.id">
            <RouterLink
              :to="{ name: 'ticket', params: { id: other.id } }"
              class="link"
              :aria-current="other.id === ticket.id ? 'page' : undefined"
            >
              {{ t('ticket.title', { n: fmt.num(other.n) }) }}
            </RouterLink>
            <span class="note">
              {{ t(`ticket.states.${other.state}`)
              }}<template v-if="other.id === ticket.id">, {{ t('ticket.thisOne') }}</template>
            </span>
          </li>
        </ul>
      </section>
    </template>
  </PublicLayout>
</template>

<style scoped>
.card {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-width: 0;
  padding: var(--space-5);
  border-radius: var(--radius-xl);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.card__title {
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-medium);
}

.head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-4);
}

.head__title {
  font-family: var(--font-display);
  font-size: var(--font-size-8xl);
  font-weight: var(--font-weight-semibold);
  line-height: var(--line-height-heading);
}

.head__state {
  padding: var(--space-1) var(--space-3);
  border-radius: var(--radius-pill);
  background: var(--color-surface-2);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
}

.head__actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-4);
}

.note {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.link {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  min-height: var(--control-height-md);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-semibold);
}

.verdict {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  padding: var(--space-4);
  border-radius: var(--radius-lg);
  background: var(--color-surface-2);
}

.verdict--good {
  background: var(--color-success-soft);
}

.verdict--good > :first-child {
  color: var(--color-success);
}

.verdict--bad {
  background: var(--color-danger-soft);
}

.verdict--bad > :first-child {
  color: var(--color-danger);
}

.verdict__title {
  font-family: var(--font-display);
  font-size: var(--font-size-4xl);
  font-weight: var(--font-weight-semibold);
  line-height: var(--line-height-heading);
}

.meaning {
  max-width: 75ch;
}

.facts {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr));
  gap: var(--space-3) var(--space-5);
  margin: 0;
}

.facts__wide {
  grid-column: 1 / -1;
}

.facts dt {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.facts dd {
  margin: 0;
  overflow-wrap: anywhere;
}

.facts__winner {
  font-weight: var(--font-weight-semibold);
}

.code {
  font-family: var(--font-mono);
}

.lots,
.all,
.out {
  margin: 0;
  padding: 0;
  list-style: none;
}

.lot {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: var(--space-1) var(--space-4);
  padding: var(--space-2-5) 0;
  border-top: var(--border-width) solid var(--color-border);
}

.lot__name {
  min-width: 0;
  overflow-wrap: anywhere;
}

.lot--won .lot__name {
  font-weight: var(--font-weight-semibold);
}

.lot__number,
.lot__numbers {
  color: var(--color-text-2);
}

.lot__won {
  padding: var(--space-0-5) var(--space-2);
  border-radius: var(--radius-pill);
  background: var(--color-accent-soft);
  color: var(--color-accent-fg);
  font-size: var(--font-size-sm);
}

.out {
  padding-inline-start: var(--space-8);
  list-style: decimal;
}

.out li {
  padding: var(--space-1) 0;
  overflow-wrap: anywhere;
}

.all li {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1) var(--space-3);
}
</style>
