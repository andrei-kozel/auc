<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AIcon } from '@/shared/ui'
import type { Link } from '@/shared/api/contract'
import { linkHost, safeHref } from '../format'

/** A lot's catalogue links (Steam, IMDb, …) as small external links; only http(s) URLs. */
const props = defineProps<{ links: Link[] | undefined; name: string }>()
const { t } = useI18n()

const items = computed(() =>
  (props.links ?? []).flatMap((link) => {
    const href = safeHref(link.url)
    return href ? [{ href, host: linkHost(href) }] : []
  }),
)
</script>

<template>
  <span v-if="items.length" class="lot-links">
    <a
      v-for="item in items"
      :key="item.href"
      :href="item.href"
      class="lot-links__link"
      target="_blank"
      rel="noopener noreferrer nofollow ugc"
      :aria-label="t('public.openLink', { name: name || t('public.nameHidden'), host: item.host })"
      :title="item.host"
    >
      <AIcon name="external-link" :size="16" />
    </a>
  </span>
</template>

<style scoped>
.lot-links {
  display: inline-flex;
  flex: 0 0 auto;
  gap: var(--space-1);
}

.lot-links__link {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: var(--control-height-sm);
  height: var(--control-height-sm);
  border-radius: var(--radius-control);
  color: var(--color-text-2);
}

@media (pointer: coarse) {
  .lot-links__link {
    width: var(--touch-target-min);
    height: var(--touch-target-min);
  }
}

.lot-links__link:hover {
  background: var(--color-surface-2);
  color: var(--color-text);
}
</style>
