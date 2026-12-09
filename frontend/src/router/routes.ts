import type { RouteRecordRaw } from 'vue-router'

export const routes: RouteRecordRaw[] = [
  {
    path: '/',
    name: 'board',
    component: () => import('@/features/auction/views/AuctionBoardView.vue'),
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
    component: () => import('@/features/moderation/ModeratorView.vue'),
    props: true,
    meta: { requiresAuth: true },
  },
  {
    path: '/wheel',
    name: 'wheel',
    component: () => import('@/features/wheel/views/WheelView.vue'),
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
    component: () => import('@/features/settings/SettingsView.vue'),
    meta: { requiresStreamer: true },
  },
  {
    // Public: the page itself checks the session, and the token must never reach a guard.
    path: '/invite',
    name: 'invite',
    component: () => import('@/features/moderators/InviteView.vue'),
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

routes.push({ path: '/:pathMatch(.*)*', redirect: '/' })
