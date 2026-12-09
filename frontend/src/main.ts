import { createApp } from 'vue'
import { createPinia } from 'pinia'

import './assets/fonts/fonts.css'
import './shared/ui/tokens/tokens.css'
import './shared/ui/tokens/theme-dark.css'
import './shared/ui/tokens/theme-light.css'
import './shared/ui/tokens/base.css'

import App from './App.vue'
import router from './router'
import { i18n } from './shared/i18n'
import { captureInviteToken } from './features/moderators/inviteToken'
import { initTheme } from './shared/ui/composables/useTheme'

initTheme()

// Before the router's first navigation: moves an invite token out of the URL fragment so no
// guard, login returnTo or history entry ever sees it.
captureInviteToken()

const app = createApp(App)

app.use(createPinia())
app.use(i18n)
app.use(router)

app.mount('#app')
