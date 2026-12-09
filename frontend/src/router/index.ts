import { createRouter, createWebHistory } from 'vue-router'
import { captureInviteToken, installInviteTokenGuard } from '@/features/moderators/inviteToken'
import { installAuthGuards } from './guards'
import { routes } from './routes'

// Must run right before createWebHistory(): that call records the starting URL (fragment
// included) and the first navigation writes it back. Stripping the invite token any later, e.g.
// in main.ts (imports run before its body), puts it back into the address bar and every guard.
captureInviteToken()

const router = createRouter({
  history: createWebHistory(import.meta.env.BASE_URL),
  routes,
})

// First guard: a link that arrives while the app runs (a fragment-only change on /invite).
installInviteTokenGuard(router)
installAuthGuards(router)

export default router
