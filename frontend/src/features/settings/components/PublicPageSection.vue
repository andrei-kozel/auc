<script setup lang="ts">
import { computed, onMounted, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABadge, ABanner, AButton, ASkeleton, ASwitch, useToast } from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import { CodeConflict, type PublicRedaction, type PublicSettings } from '@/shared/api/generated/dto'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useAuthStore } from '@/features/auth/store'
import { publicPageApi } from '../publicPageApi'
import SettingRow from './SettingRow.vue'

/**
 * Settings → Public page (M5-04, m5-design §9.1): who sees what on `/@handle`. Each switch saves
 * on its own (with the version read); hidden nicknames can be shown again unless an admin hid
 * them. Changes reach the public page within about 30 seconds (edge purge, PD5-3).
 */
const { t } = useI18n()
const toast = useToast()
const auth = useAuthStore()
const handle = computed(() => auth.me?.streamer?.handle ?? '')

const settings = shallowRef<PublicSettings | null>(null)
const redactions = shallowRef<PublicRedaction[]>([])
const status = ref<'loading' | 'ready' | 'error'>('loading')
const saving = ref(false)
const unhiding = ref<string | null>(null)

type Flag = 'private' | 'showNicknames' | 'showLiveTotals' | 'showHistoryTotals' | 'profanityFilter'

const flags = computed<{ key: Flag; label: string; description: string }[]>(() => [
  { key: 'private', label: t('publicPage.private'), description: t('publicPage.privateHint') },
  {
    key: 'showNicknames',
    label: t('publicPage.showNicknames'),
    description: t('publicPage.showNicknamesHint'),
  },
  {
    key: 'showLiveTotals',
    label: t('publicPage.showLiveTotals'),
    description: t('publicPage.showLiveTotalsHint'),
  },
  {
    key: 'showHistoryTotals',
    label: t('publicPage.showHistoryTotals'),
    description: t('publicPage.showHistoryTotalsHint'),
  },
  {
    key: 'profanityFilter',
    label: t('publicPage.profanityFilter'),
    description: t('publicPage.profanityFilterHint'),
  },
])

const nicknames = computed(() => redactions.value.filter((r) => r.kind === 'participant'))
const lotNames = computed(() => redactions.value.filter((r) => r.kind === 'lot'))

async function load() {
  status.value = 'loading'
  try {
    const [loaded, list] = await Promise.all([publicPageApi.settings(), publicPageApi.redactions()])
    settings.value = loaded
    redactions.value = list.items ?? []
    status.value = 'ready'
  } catch {
    status.value = 'error'
  }
}

onMounted(load)

async function setFlag(key: Flag, value: boolean) {
  const current = settings.value
  if (!current || saving.value) return
  saving.value = true
  // Optimistic: the switch moves at once and goes back if the save fails.
  settings.value = { ...current, [key]: value }
  try {
    settings.value = await publicPageApi.saveSettings({ ...current, [key]: value })
    toast.show({ message: t('publicPage.saved'), tone: 'success' })
  } catch (error) {
    settings.value = current
    if (isApiError(error, CodeConflict)) {
      // Changed in another tab: show what is stored now and let the streamer choose again.
      toast.show({ message: t('publicPage.conflict'), tone: 'danger', duration: 10000 })
      try {
        settings.value = await publicPageApi.settings()
      } catch {
        /* keep the old values; the next save reports the problem */
      }
    } else {
      toast.show({
        message: `${t('publicPage.saveFailed')} ${apiErrorMessage(error, t)}`,
        tone: 'danger',
      })
    }
  } finally {
    saving.value = false
  }
}

async function unhide(redaction: PublicRedaction) {
  if (unhiding.value) return
  unhiding.value = redaction.id
  try {
    await publicPageApi.unhide(redaction.id)
    redactions.value = redactions.value.filter((r) => r.id !== redaction.id)
    toast.show({ message: t('publicPage.unhidden'), tone: 'success' })
  } catch (error) {
    toast.show({
      message: `${t('publicPage.unhideFailed')} ${apiErrorMessage(error, t)}`,
      tone: 'danger',
    })
  } finally {
    unhiding.value = null
  }
}
</script>

<template>
  <section id="public" class="settings__card" aria-labelledby="settings-public">
    <h2 id="settings-public" class="settings__h2 public-page__h2">{{ t('publicPage.title') }}</h2>
    <p class="public-page__lead">
      {{ t('publicPage.lead') }}
      <a
        v-if="handle"
        :href="`/@${handle}`"
        target="_blank"
        rel="noopener"
        class="public-page__open"
        data-test="public-page-open"
        >{{ t('publicPage.open') }}</a
      >
    </p>

    <ABanner v-if="status === 'error'" tone="danger">
      {{ t('publicPage.loadFailed') }}
      <template #actions>
        <AButton variant="secondary" size="sm" data-test="public-page-retry" @click="load">{{
          t('common.retry')
        }}</AButton>
      </template>
    </ABanner>

    <div
      v-else-if="status === 'loading'"
      class="public-page__loading"
      aria-busy="true"
      role="status"
      :aria-label="t('publicPage.loading')"
    >
      <ASkeleton v-for="n in 3" :key="n" shape="block" height="44px" />
    </div>

    <template v-else-if="settings">
      <SettingRow v-for="flag in flags" :key="flag.key">
        <ASwitch
          :model-value="settings[flag.key]"
          :label="flag.label"
          :description="flag.description"
          :disabled="saving"
          :data-test="`public-${flag.key}`"
          @update:model-value="(value: boolean) => setFlag(flag.key, value)"
        />
      </SettingRow>
      <p class="public-page__note">{{ t('publicPage.delay') }}</p>

      <h3 class="public-page__h3">{{ t('publicPage.hiddenTitle') }}</h3>
      <p v-if="nicknames.length === 0 && lotNames.length === 0" class="public-page__empty">
        {{ t('publicPage.hiddenEmpty') }}
      </p>
      <ul v-else class="public-page__list" data-test="public-hidden">
        <li v-for="item in nicknames" :key="item.id" class="public-page__row">
          <span class="public-page__name">{{ item.nickname }}</span>
          <ABadge v-if="item.byAdmin" tone="warning" size="sm">{{
            t('publicPage.byAdmin')
          }}</ABadge>
          <AButton
            v-else
            variant="ghost"
            size="sm"
            :loading="unhiding === item.id"
            :data-test="`unhide-${item.id}`"
            @click="unhide(item)"
            >{{ t('publicPage.unhide') }}</AButton
          >
        </li>
        <li v-for="item in lotNames" :key="item.id" class="public-page__row">
          <span class="public-page__name">{{
            t('publicPage.lotIn', { lot: item.lotName ?? '', auction: item.auctionName ?? '' })
          }}</span>
          <ABadge tone="warning" size="sm">{{ t('publicPage.byAdmin') }}</ABadge>
        </li>
      </ul>
      <p class="public-page__note">{{ t('publicPage.hiddenHint') }}</p>
    </template>
  </section>
</template>

<style scoped>
/* SettingsView's scoped .settings__h2 does not reach into this component. */
.public-page__h2 {
  padding-bottom: var(--space-3);
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-medium);
}

.public-page__lead,
.public-page__note,
.public-page__empty {
  color: var(--color-text-2);
}

.public-page__note {
  font-size: var(--font-size-md);
}

.public-page__open {
  display: inline-block;
  padding-block: var(--space-1) var(--space-3);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}

.public-page__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.public-page__h3 {
  margin-top: var(--space-5);
  padding-bottom: var(--space-2);
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-medium);
}

.public-page__list {
  display: flex;
  flex-direction: column;
  margin: 0 0 var(--space-2);
  padding: 0;
  list-style: none;
}

.public-page__row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-3);
  min-height: var(--control-height-md);
  padding: var(--space-1) 0;
  border-top: var(--border-width) solid var(--color-border);
}

.public-page__name {
  flex: 1 1 160px;
  min-width: 0;
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}
</style>
