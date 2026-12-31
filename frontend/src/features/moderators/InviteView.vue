<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ABanner, AButton, ALogo, ASkeleton } from '@/shared/ui'
import { isApiError, isUnauthorized } from '@/shared/api/http'
import type { InvitePreview } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { useAuthStore } from '@/features/auth/store'
import { useModerationStore } from '@/features/moderation/store'
import { acceptInvite, previewInvite } from './api'
import { clearInviteToken, inviteTokenArrivals, readInviteToken } from './inviteToken'

/**
 * The page behind `/invite#t=<token>` (m4-design §2.2). The router has already moved the token
 * from the fragment to sessionStorage (see `inviteToken.ts`), and tells this page when a new
 * link arrives while it is open. The token is only ever sent in request bodies, and never put
 * in a URL (not even the login `returnTo`).
 */
type Outcome =
  | 'loading'
  | 'ready'
  | 'accepted'
  | 'invalid'
  | 'ownInvite'
  | 'alreadyModerator'
  | 'limit'
  | 'rateLimited'
  | 'unreachable'
  | 'failed'

const router = useRouter()
const auth = useAuthStore()
const moderation = useModerationStore()
const { t } = useI18n()
const format = useFormat()

const outcome = ref<Outcome>('loading')
const preview = ref<InvitePreview | null>(null)
const accepting = ref(false)
let token: string | null = null
// Bumped by every load: answers that come back for an earlier token are dropped.
let generation = 0

// Invite pages must not be indexed; the tag lives only while this page is mounted.
let robots: HTMLMetaElement | null = null

const permissionLabel = (name: string) => t(`moderators.permissions.${name}`)
const presetLabel = computed(() =>
  preview.value ? t(`moderators.presets.${preview.value.preset}`) : '',
)
const streamerName = computed(() => preview.value?.streamerName ?? '')
/** M4-08: after accepting, the streamer's board for moderators (no handle needed). */
const moderatorPath = computed(() =>
  preview.value ? `/mod/${encodeURIComponent(preview.value.streamerHandle)}` : '/mod',
)

function fail(error: unknown): void {
  if (isApiError(error, 'invite_invalid') || (isApiError(error) && error.status === 404)) {
    // Dead for everyone: nothing left to retry.
    clearInviteToken()
    outcome.value = 'invalid'
  } else if (isApiError(error, 'own_invite')) {
    outcome.value = 'ownInvite'
  } else if (isApiError(error, 'already_moderator')) {
    outcome.value = 'alreadyModerator'
  } else if (isApiError(error, 'limit')) {
    outcome.value = 'limit'
  } else if (isApiError(error) && error.status === 429) {
    outcome.value = 'rateLimited'
  } else if (isApiError(error, 'network')) {
    outcome.value = 'unreachable'
  } else {
    outcome.value = 'failed'
  }
}

async function load(): Promise<void> {
  const current = ++generation
  const stale = () => current !== generation
  outcome.value = 'loading'
  preview.value = null
  accepting.value = false
  token = readInviteToken()
  if (token === null) {
    outcome.value = 'invalid'
    return
  }
  // The router guard skips public routes, so the session may not be known yet.
  try {
    await auth.ensureLoaded()
  } catch {
    if (!stale()) outcome.value = 'unreachable'
    return
  }
  if (stale()) return
  if (!auth.isAuthenticated) {
    await toLogin()
    return
  }
  try {
    const loaded = await previewInvite(token)
    if (stale()) return
    preview.value = loaded
    outcome.value = 'ready'
  } catch (error) {
    if (stale()) return
    if (isUnauthorized(error)) {
      await toLogin()
      return
    }
    fail(error)
  }
}

/** The token stays in sessionStorage; only the bare path travels through the login. */
async function toLogin(): Promise<void> {
  await router.replace({ path: '/login', query: { returnTo: '/invite' } })
}

async function accept(): Promise<void> {
  if (accepting.value || token === null) return
  const current = generation
  const stale = () => current !== generation
  accepting.value = true
  try {
    await acceptInvite(token)
    if (stale()) return
    clearInviteToken()
    // The list of streamers this user moderates changed: the next read must not reuse it.
    moderation.reset()
    outcome.value = 'accepted'
  } catch (error) {
    if (stale()) return
    if (isUnauthorized(error)) {
      await toLogin()
      return
    }
    fail(error)
  } finally {
    if (!stale()) accepting.value = false
  }
}

onMounted(() => {
  robots = document.createElement('meta')
  robots.name = 'robots'
  robots.content = 'noindex'
  document.head.appendChild(robots)
  void load()
})
// A second link pasted into this tab: same route, so the page is not remounted.
watch(inviteTokenArrivals, () => void load())
onBeforeUnmount(() => robots?.remove())

const terminal = computed(() =>
  (['invalid', 'ownInvite', 'alreadyModerator', 'limit', 'accepted'] as Outcome[]).includes(
    outcome.value,
  ),
)
</script>

<template>
  <main class="invite">
    <section class="invite__card" :aria-busy="outcome === 'loading'">
      <ALogo :label="t('app.name')" />
      <h1 class="invite__title" data-testid="truncation-check">{{ t('invite.title') }}</h1>

      <div v-if="outcome === 'loading'" class="invite__loading" data-test="invite-loading">
        <ASkeleton shape="text" width="60%" />
        <ASkeleton shape="block" height="96px" />
        <span class="a-sr-only">{{ t('invite.loading') }}</span>
      </div>

      <template v-else-if="outcome === 'accepted'">
        <ABanner tone="success" data-test="invite-success">
          {{ t('invite.success', { name: streamerName }) }}
        </ABanner>
        <RouterLink class="invite__link" :to="moderatorPath" data-test="invite-continue">
          {{ t('invite.openApp') }}
        </RouterLink>
      </template>

      <template v-else-if="outcome === 'invalid'">
        <ABanner tone="danger" icon="alert-triangle" data-test="invite-invalid">
          {{ t('invite.invalid') }}
        </ABanner>
        <p class="invite__hint">{{ t('invite.invalidHint') }}</p>
      </template>

      <template v-else-if="outcome === 'ownInvite'">
        <ABanner tone="warning" data-test="invite-own">{{ t('invite.ownInvite') }}</ABanner>
        <p class="invite__hint">{{ t('invite.ownInviteHint') }}</p>
      </template>

      <template v-else-if="outcome === 'alreadyModerator'">
        <ABanner tone="info" data-test="invite-already">
          {{ t('invite.alreadyModerator', { name: streamerName }) }}
        </ABanner>
        <RouterLink class="invite__link" :to="moderatorPath" data-test="invite-continue">
          {{ t('invite.openApp') }}
        </RouterLink>
      </template>

      <template v-else-if="outcome === 'limit'">
        <ABanner tone="warning" data-test="invite-limit">
          {{ t('invite.limit', { name: streamerName }) }}
        </ABanner>
        <p class="invite__hint">{{ t('invite.limitHint') }}</p>
      </template>

      <template v-else-if="preview === null">
        <ABanner
          :tone="outcome === 'rateLimited' ? 'warning' : 'danger'"
          :icon="outcome === 'rateLimited' ? undefined : 'alert-triangle'"
          data-test="invite-error"
        >
          {{
            outcome === 'rateLimited'
              ? t('invite.rateLimited')
              : outcome === 'unreachable'
                ? t('invite.unreachable')
                : t('invite.failed')
          }}
          <template #actions>
            <AButton size="sm" variant="secondary" @click="load">{{ t('common.retry') }}</AButton>
          </template>
        </ABanner>
      </template>

      <!-- An invite that leads nowhere still leads somewhere (PG-14). -->
      <RouterLink
        v-if="outcome === 'invalid' || outcome === 'ownInvite' || outcome === 'limit'"
        class="invite__link"
        to="/"
        data-test="invite-start"
        >{{ t('notFound.start') }}</RouterLink
      >

      <template v-if="preview !== null && !terminal && outcome !== 'loading'">
        <ABanner v-if="outcome === 'rateLimited'" tone="warning" compact data-test="invite-error">
          {{ t('invite.rateLimited') }}
        </ABanner>
        <ABanner
          v-else-if="outcome === 'unreachable' || outcome === 'failed'"
          tone="danger"
          icon="alert-triangle"
          compact
          data-test="invite-error"
        >
          {{ outcome === 'unreachable' ? t('invite.unreachable') : t('invite.failed') }}
        </ABanner>

        <p class="invite__lead">
          {{
            t('invite.lead', { name: preview.streamerName, handle: '@' + preview.streamerHandle })
          }}
        </p>
        <dl class="invite__facts">
          <dt>{{ t('invite.preset') }}</dt>
          <dd data-test="invite-preset">{{ presetLabel }}</dd>
          <dt>{{ t('invite.permissions') }}</dt>
          <dd>
            <ul class="invite__permissions">
              <li v-for="name in preview.permissions" :key="name">{{ permissionLabel(name) }}</li>
            </ul>
          </dd>
        </dl>
        <p class="invite__expires">
          {{ t('invite.expires', { date: format.dateTime(preview.expiresAt) }) }}
        </p>
        <AButton block :loading="accepting" data-test="invite-accept" @click="accept">
          {{ t('invite.accept') }}
        </AButton>
      </template>
    </section>
  </main>
</template>

<style scoped>
.invite {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 100dvh;
  padding: var(--space-5);
  background: var(--color-bg);
}

.invite__card {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  width: 100%;
  max-width: 480px;
}

.invite__title {
  font-family: var(--font-display);
  font-size: var(--font-size-6xl);
  font-weight: var(--font-weight-medium);
  line-height: var(--line-height-tight);
}

.invite__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.invite__lead {
  font-size: var(--font-size-xl);
}

.invite__facts {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.invite__facts dt {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.invite__facts dd {
  margin: 0;
  font-weight: var(--font-weight-medium);
}

.invite__permissions {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: 0;
  list-style: none;
  font-weight: var(--font-weight-regular, 400);
}

.invite__hint,
.invite__expires {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.invite__link {
  display: inline-flex;
  align-items: center;
  align-self: flex-start;
  min-height: var(--touch-target-min);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}
</style>
