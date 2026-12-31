import { createApp } from 'vue'
import { createPinia } from 'pinia'

import './assets/fonts/fonts.css'
import './shared/ui/tokens/tokens.css'
import './shared/ui/tokens/theme-dark.css'
import './shared/ui/tokens/theme-light.css'
import './shared/ui/tokens/base.css'

import App from './App.vue'
import router from './router'
import { followThemeDefault, themeDefaultFor } from './router/themeDefault'
import { applyDocumentLang, i18n, loadLocaleMessages } from './shared/i18n'
import { initTheme } from './shared/ui/composables/useTheme'

// Without a stored choice public pages follow the device and the app is dark; the address says
// which one this is before the first navigation resolves.
initTheme(themeDefaultFor(router.resolve(window.location.pathname)))
followThemeDefault(router)

const app = createApp(App)

app.use(createPinia())
app.use(i18n)
app.use(router)

// Only the active language's messages ship with the page; mount once they are here. If they
// cannot load (offline), try English for this page (the stored choice stays), and mount anyway.
void loadLocaleMessages(i18n.global.locale.value)
  .catch(() =>
    loadLocaleMessages('en').then(() => {
      i18n.global.locale.value = 'en'
      applyDocumentLang('en')
    }),
  )
  .catch(() => {})
  .finally(() => app.mount('#app'))
