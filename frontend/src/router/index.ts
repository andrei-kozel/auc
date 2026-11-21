import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'

const routes: RouteRecordRaw[] = []

// Living style guide; dev builds only, so it never ships to production.
if (import.meta.env.DEV) {
  routes.push(
    {
      path: '/design-system',
      name: 'design-system',
      component: () => import('../dev/design-system/DesignSystemView.vue'),
    },
    { path: '/', redirect: '/design-system' },
  )
}

const router = createRouter({
  history: createWebHistory(import.meta.env.BASE_URL),
  routes,
})

export default router
