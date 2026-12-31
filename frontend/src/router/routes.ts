import type { NavigationGuardWithThis, RouteRecordRaw } from 'vue-router'
import { withMessages } from '@/shared/i18n'
import { askEarly } from '@/shared/api/early'
import { currentAuctionPath, moderatingPath } from '@/shared/api/paths'

/** Handles are `^[a-z0-9_]{3,25}$` (ADR-0011); routes match case-insensitively. */
const handle = ':handle([a-z0-9_]{3,25})'

/**
 * The public API answers the canonical (lower-case) handle only, and one spelling keeps the
 * edge cache to one copy: `/@Carlic` becomes `/@carlic`.
 */
const lowerCaseHandle: NavigationGuardWithThis<undefined> = (to) => {
  const value = to.params.handle
  if (typeof value !== 'string' || value === value.toLowerCase()) return true
  const lower = value.toLowerCase()
  if (to.name) {
    return {
      name: to.name,
      params: { ...to.params, handle: lower },
      query: to.query,
      hash: to.hash,
      replace: true,
    }
  }
  return {
    path: to.path.replace(`/@${value}`, `/@${lower}`),
    query: to.query,
    hash: to.hash,
    replace: true,
  }
}

/** Asks for a page's first answer next to its code, not after it. Runs once: code is kept. */
function asking<T>(path: string, load: () => Promise<T>): () => Promise<T> {
  return () => {
    askEarly(path)
    return load()
  }
}

export const routes: RouteRecordRaw[] = [
  {
    path: '/',
    name: 'board',
    component: asking(
      currentAuctionPath,
      () => import('@/features/auction/views/AuctionBoardView.vue'),
    ),
    // A user without a handle who moderates someone lands on their list (M4-08).
    meta: { requiresStreamer: true, moderatorHome: true },
  },
  {
    // M4-08: the streamers this user moderates. No handle needed: moderators need not stream.
    path: '/mod',
    name: 'moderating',
    component: () => import('@/features/moderation/ModeratingListView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/mod/:handle',
    name: 'moderator',
    // The tabs of a moderator's pages are among the dashboard's texts.
    component: asking(
      moderatingPath,
      withMessages('dashboard', () => import('@/features/moderation/ModeratorView.vue')),
    ),
    props: true,
    meta: { requiresAuth: true },
  },
  {
    // M5-05: a moderator with View amounts sees the streamer's dashboard (`?streamer=`).
    path: '/mod/:handle/dashboard',
    name: 'moderator-dashboard',
    component: withMessages('dashboard', () => import('@/features/dashboard/DashboardView.vue')),
    props: true,
    meta: { requiresAuth: true },
  },
  {
    path: '/dashboard',
    name: 'dashboard',
    component: withMessages('dashboard', () => import('@/features/dashboard/DashboardView.vue')),
    meta: { requiresStreamer: true },
  },
  {
    path: '/dashboard/viewers/:participantId',
    name: 'dashboard-viewer',
    component: withMessages(
      'dashboard',
      () => import('@/features/dashboard/ViewerProfileView.vue'),
    ),
    props: true,
    meta: { requiresStreamer: true },
  },
  {
    path: '/wheel',
    name: 'wheel',
    component: asking(
      currentAuctionPath,
      withMessages('wheelGame', () => import('@/features/wheel/views/WheelView.vue')),
    ),
    meta: { requiresStreamer: true },
  },
  {
    path: '/account',
    name: 'account',
    component: () => import('@/features/account/AccountView.vue'),
    meta: { requiresStreamer: true },
  },
  {
    path: '/history',
    name: 'history',
    component: () => import('@/features/history/HistoryListView.vue'),
    meta: { requiresStreamer: true },
  },
  {
    path: '/history/:id',
    name: 'history-result',
    component: () => import('@/features/history/AuctionResultView.vue'),
    props: true,
    meta: { requiresStreamer: true },
  },
  {
    path: '/redemptions',
    name: 'redemptions',
    component: () => import('@/features/redemptions/RedemptionsView.vue'),
    meta: { requiresStreamer: true },
  },
  {
    path: '/settings',
    name: 'settings',
    component: withMessages(
      ['wheelGame', 'aiSettings'],
      () => import('@/features/settings/SettingsView.vue'),
    ),
    meta: { requiresStreamer: true },
  },
  {
    // Public: the page itself checks the session, and the token must never reach a guard.
    path: '/invite',
    name: 'invite',
    component: () => import('@/features/moderators/InviteView.vue'),
  },
  // M5 public pages (m5-design §9.1): anonymous, never call /api/v1 (PD5-4).
  {
    path: `/@${handle}`,
    name: 'public-history',
    component: () => import('@/features/public/PublicHistoryView.vue'),
    props: true,
    beforeEnter: lowerCaseHandle,
    meta: { public: true },
  },
  {
    path: `/@${handle}/auctions/:id`,
    name: 'public-auction',
    component: () => import('@/features/public/PublicAuctionView.vue'),
    props: true,
    beforeEnter: lowerCaseHandle,
    meta: { public: true },
  },
  {
    path: `/@${handle}/live`,
    name: 'public-live',
    component: () => import('@/features/public/PublicLiveView.vue'),
    props: true,
    beforeEnter: lowerCaseHandle,
    meta: { public: true },
  },
  {
    // M7-03: anyone may check a verifiable spin (m7-wheels-design §4).
    path: '/tickets/:id',
    name: 'ticket',
    component: withMessages('ticket', () => import('@/features/tickets/TicketView.vue')),
    props: true,
    meta: { public: true },
  },
  {
    // M5-09: anyone may ask for their data; a session is needed only for "prove it with Twitch".
    path: '/privacy',
    name: 'privacy',
    component: () => import('@/features/privacy/PrivacyRequestView.vue'),
    meta: { public: true },
  },
  {
    path: '/privacy/status',
    name: 'privacy-status',
    component: () => import('@/features/privacy/PrivacyStatusView.vue'),
    meta: { public: true },
  },
  {
    path: '/login',
    name: 'login',
    component: () => import('@/features/auth/views/LoginView.vue'),
    meta: { guestOnly: true },
  },
  {
    path: '/onboarding/handle',
    name: 'onboarding-handle',
    component: () => import('@/features/auth/views/HandleOnboardingView.vue'),
    meta: { onboarding: true },
  },
]

// Living style guide; dev builds only, so it never ships to production.
if (import.meta.env.DEV) {
  routes.push({
    path: '/design-system',
    name: 'design-system',
    component: () => import('../dev/design-system/DesignSystemView.vue'),
  })
}

// An unknown address says so, to anyone; it does not open the board without a word (PG-15).
routes.push({
  path: '/:pathMatch(.*)*',
  name: 'not-found',
  component: () => import('@/features/notfound/NotFoundView.vue'),
})
