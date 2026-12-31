<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABadge, AConsoleLogo, AIcon, ATooltip } from '@/shared/ui'
import type { Bid, LotHeader } from '@/shared/api/contract'
import { linkHost, safeHref } from '@/shared/lib/links'
import { askedLinks, askedTitle, messageLine } from '../asked'
import { useAuctionStore } from '../store'

/**
 * What a queued bid asks for: the title AI found in place of the message, which stays one hover
 * or tap away, and links to it. Without a title the message itself. All of it is shown as text.
 */
const props = defineProps<{
  bid: Bid
  /** The lot the bid would join; its links serve a bid that has none. */
  lot?: LotHeader
}>()

const { t, te } = useI18n()
const store = useAuctionStore()

const asked = computed(() => askedTitle(props.bid))
/** The message says more than the title: worth showing. */
const original = computed(() => {
  const line = messageLine(props.bid)
  return line && line.toLowerCase() !== asked.value?.title.toLowerCase() ? props.bid.message : ''
})
const otherType = computed(() => !!asked.value && asked.value.type !== store.meta?.type)
/** "game · 2024": the parts that are known. */
const facts = computed(() => {
  const key = `aiCheck.type.${asked.value?.type}`
  return [te(key) ? t(key) : '', asked.value?.year ? String(asked.value.year) : '']
    .filter(Boolean)
    .join(' · ')
})
const exclusiveLabel = computed(() => {
  const key = `lots.exclusive.${asked.value?.exclusive}`
  return te(key) ? t(key) : ''
})

const found = computed(() => askedLinks(props.bid, props.lot?.links, store.meta?.type))
const links = computed(() =>
  found.value.links.flatMap((link) => {
    const href = safeHref(link.url)
    if (!href) return []
    const key = `aiCheck.stores.${link.kind}`
    const name = te(key) ? t(key) : linkHost(href)
    return [{ href, name: found.value.search ? t('aiCheck.searchOn', { store: name }) : name }]
  }),
)
const linkTitle = computed(() => asked.value?.title ?? messageLine(props.bid))

/** Hover and focus show the message; a tap keeps it until the next one. */
const pinned = ref(false)
</script>

<template>
  <div class="bid-request">
    <div v-if="asked" class="bid-request__title" data-test="check-item">
      <AIcon
        name="sparkle"
        :size="14"
        class="bid-request__ai"
        :label="t('aiCheck.label')"
        :title="t('aiCheck.label')"
      />
      <ATooltip v-if="original" :open="pinned || undefined" class="bid-request__tip">
        <template #default="{ describedBy }">
          <button
            type="button"
            class="bid-request__name bid-request__name--more"
            :aria-describedby="describedBy"
            data-test="bid-title"
            @click="pinned = !pinned"
            @blur="pinned = false"
          >
            {{ asked.title }}
          </button>
        </template>
        <template #content>
          <span class="bid-request__original" data-test="bid-original"
            >{{ t('aiCheck.original') }} {{ original }}</span
          >
        </template>
      </ATooltip>
      <strong v-else class="bid-request__name" data-test="bid-title">{{ asked.title }}</strong>
      <AConsoleLogo :console="asked.exclusive" :label="exclusiveLabel" :size="14" />
      <span class="bid-request__facts a-num">{{ facts }}</span>
      <ABadge
        v-if="!asked.confirmed"
        size="sm"
        :title="t('aiCheck.guessHint')"
        data-test="check-guess"
        >{{ t('aiCheck.guess')
        }}<span class="a-visually-hidden">. {{ t('aiCheck.guessHint') }}</span></ABadge
      >
      <ABadge
        v-if="otherType"
        tone="warning"
        size="sm"
        :title="t('aiCheck.otherTypeHint')"
        data-test="check-other-type"
        >{{ t('aiCheck.otherType') }}</ABadge
      >
    </div>
    <p v-else-if="bid.message" class="bid-request__message" data-test="bid-message">
      {{ bid.message }}
    </p>
    <p v-else class="bid-request__message bid-request__message--empty">
      {{ t('queue.noMessage') }}
    </p>
    <p v-if="links.length" class="bid-request__links">
      <a
        v-for="link in links"
        :key="link.href"
        :href="link.href"
        class="bid-request__link"
        target="_blank"
        rel="noopener noreferrer nofollow"
        draggable="false"
        :aria-label="t('aiCheck.linkLabel', { title: linkTitle, store: link.name })"
        data-test="check-link"
        >{{ link.name }}</a
      >
    </p>
  </div>
</template>

<style scoped>
.bid-request {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.bid-request__title {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1) var(--space-1-5);
}

.bid-request__ai {
  flex: none;
  color: var(--color-accent-fg);
}

.bid-request__tip {
  min-width: 0;
}

.bid-request__name {
  min-width: 0;
  font-size: var(--font-size-base);
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.bid-request__name--more {
  min-height: var(--control-height-xs);
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--color-text);
  text-align: start;
  text-decoration: underline dotted var(--color-text-3);
  text-underline-offset: 3px;
}

.bid-request__original {
  overflow-wrap: anywhere;
  white-space: pre-line;
}

.bid-request__facts {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.bid-request__message {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
  overflow-wrap: anywhere;
}

.bid-request__message--empty {
  color: var(--color-text-3);
}

.bid-request__links {
  display: flex;
  flex-wrap: wrap;
  gap: 0 var(--space-3);
  font-size: var(--font-size-md);
}

.bid-request__link {
  display: inline-flex;
  align-items: center;
  min-height: var(--control-height-xs);
  overflow-wrap: anywhere;
}
</style>
