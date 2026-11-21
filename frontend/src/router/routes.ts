import type { RouteRecordRaw } from 'vue-router'

export const routes: RouteRecordRaw[] = [
  {
    path: '/',
    name: 'home',
    component: () => import('@/features/home/HomeView.vue'),
    meta: { requiresStreamer: true },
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
