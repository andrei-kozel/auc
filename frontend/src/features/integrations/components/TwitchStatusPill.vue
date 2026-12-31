<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { AStatusPill } from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import { useIntegrationsStore } from '../store'
import { pillOf, statusText } from '../status'

/**
 * Board top bar (M3-07): Twitch channel points status and the open redemptions count, linking
 * to /redemptions. Shown only while channel points are connected.
 */
const { t } = useI18n()
const fmt = useFormat()
const store = useIntegrationsStore()

onMounted(() => {
  void store.ensureLoaded().catch(() => {})
})

const text = computed(() => statusText(store.twitch, t))
const open = computed(() =>
  store.unsettled > 0
    ? t('integrations.pillOpen', { n: fmt.num(store.unsettled) }, store.unsettled)
    : '',
)
</script>

<template>
  <RouterLink
    v-if="store.connected"
    to="/redemptions"
    class="twitch-pill"
    :aria-label="t('integrations.pillLabel', { status: [text, open].filter(Boolean).join(', ') })"
    data-test="twitch-pill"
  >
    <AStatusPill :status="pillOf(store.twitch)">
      {{ t('integrations.monogram') }} · {{ text
      }}<template v-if="open">
        · <span class="a-num">{{ open }}</span></template
      >
    </AStatusPill>
  </RouterLink>
</template>

<style scoped>
.twitch-pill {
  display: inline-flex;
  border-radius: var(--radius-pill);
  color: inherit;
  text-decoration: none;
  transition: filter var(--duration-fast) var(--ease-standard);
}

/* The pill's colour says the state: hover only makes it lighter or darker. */
.twitch-pill:hover {
  filter: brightness(1.25);
}

[data-theme='light'] .twitch-pill:hover {
  filter: brightness(0.94);
}
</style>
