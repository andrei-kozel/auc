import { createApp } from 'vue'
import { createPinia } from 'pinia'

import '../assets/fonts/fonts.css'
import '../shared/ui/tokens/tokens.css'
import '../shared/ui/tokens/theme-dark.css'
import '../shared/ui/tokens/theme-light.css'
import '../shared/ui/tokens/base.css'

import AdminApp from './AdminApp.vue'
import { createAdminRouter } from './router'

// The admin SPA (m5-design §9.4): its own entry, router and store; it imports shared/ui and
// the generated DTOs only, never the app's stores or API client.
createApp(AdminApp).use(createPinia()).use(createAdminRouter()).mount('#admin')
