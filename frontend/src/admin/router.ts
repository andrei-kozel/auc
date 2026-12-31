import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'

/** The admin SPA's routes (m5-design §9.4); served on the admin host only. */
export const routes: RouteRecordRaw[] = [
  { path: '/', name: 'home', component: () => import('./views/HomeView.vue') },
  { path: '/users', name: 'users', component: () => import('./views/UsersView.vue') },
  {
    path: '/users/:id',
    name: 'user',
    component: () => import('./views/UserView.vue'),
    props: true,
  },
  { path: '/reports', name: 'reports', component: () => import('./views/ReportsView.vue') },
  { path: '/privacy', name: 'privacy', component: () => import('./views/PrivacyListView.vue') },
  {
    path: '/privacy/:id',
    name: 'privacy-request',
    component: () => import('./views/PrivacyView.vue'),
    props: true,
  },
  { path: '/features', name: 'features', component: () => import('./views/FeaturesView.vue') },
  { path: '/audit', name: 'audit', component: () => import('./views/AuditView.vue') },
  { path: '/:pathMatch(.*)*', redirect: '/' },
]

export function createAdminRouter() {
  return createRouter({ history: createWebHistory(), routes })
}
