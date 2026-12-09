<script setup lang="ts">
import { onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { AInput, ASourceBadge } from '@/shared/ui'
import type { ViewerMatch } from '@/shared/api/generated/dto'
import { MaxNicknameLength } from '@/shared/api/contract'
import { sourceLabel } from '@/features/auction/sources'
import { dashboardApi } from '../api'

/**
 * "Find a viewer" (streamer only): nickname prefix, any letter case, ≤ 20 results as links to
 * the profile. Searches 250 ms after typing stops; a newer search aborts the older one.
 */
const { t } = useI18n()
const q = ref('')
const items = shallowRef<ViewerMatch[]>()
const failed = ref(false)
let timer: ReturnType<typeof setTimeout> | undefined
let controller: AbortController | undefined

function cancel() {
  const prev = controller
  controller = undefined
  prev?.abort()
}

async function search(value: string) {
  cancel()
  const mine = new AbortController()
  controller = mine
  try {
    const result = await dashboardApi.search(value, mine.signal)
    if (controller !== mine) return
    items.value = result.items
    failed.value = false
  } catch {
    if (controller !== mine) return
    items.value = undefined
    failed.value = true
  }
}

watch(q, (value) => {
  clearTimeout(timer)
  cancel()
  const trimmed = value.trim()
  if (!trimmed) {
    items.value = undefined
    failed.value = false
    return
  }
  timer = setTimeout(() => void search(trimmed), 250)
})

onBeforeUnmount(() => {
  clearTimeout(timer)
  cancel()
})
</script>

<template>
  <div class="search" role="search" data-test="viewer-search">
    <AInput
      v-model="q"
      type="search"
      icon-start="search"
      :label="t('dashboard.search.label')"
      :placeholder="t('dashboard.search.placeholder')"
      :maxlength="MaxNicknameLength"
      autocomplete="off"
    />
    <div class="search__results" aria-live="polite">
      <p v-if="failed" class="search__note">{{ t('dashboard.search.failed') }}</p>
      <p v-else-if="items && !items.length" class="search__note" data-test="search-none">
        {{ t('dashboard.search.none', { q: q.trim() }) }}
      </p>
      <ul v-else-if="items" class="search__list" :aria-label="t('dashboard.search.results')">
        <li v-for="match in items" :key="match.participantId">
          <RouterLink
            :to="{ name: 'dashboard-viewer', params: { participantId: match.participantId } }"
            class="search__link"
            data-test="search-result"
          >
            <span class="search__name">{{ match.nickname }}</span>
            <ASourceBadge :source="match.source" :label="sourceLabel(match.source, t)" />
          </RouterLink>
        </li>
      </ul>
    </div>
  </div>
</template>

<style scoped>
.search {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
}

.search__results:empty {
  display: none;
}

.search__note {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.search__list {
  display: flex;
  flex-direction: column;
  margin: 0;
  padding: var(--space-1);
  border-radius: var(--radius-md);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
  list-style: none;
}

.search__link {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  min-height: 44px;
  padding: 0 var(--space-3);
  border-radius: var(--radius-sm);
  color: var(--color-text);
  text-decoration: none;
}

.search__link:hover {
  background: var(--color-surface-2);
}

.search__name {
  font-weight: var(--font-weight-semibold);
  overflow-wrap: anywhere;
}
</style>
