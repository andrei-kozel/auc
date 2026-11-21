import { fileURLToPath, URL } from 'node:url'

import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import vueDevTools from 'vite-plugin-vue-devtools'

// Backend for the dev-server proxy. Override when 8080 is taken: AUC_API_URL=http://localhost:8081
const apiUrl = process.env.AUC_API_URL ?? 'http://localhost:8080'
const wsUrl = apiUrl.replace(/^http/, 'ws')

// https://vite.dev/config/
export default defineConfig({
  plugins: [vue(), vueDevTools()],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  define: {
    // vue-i18n feature flags: Composition API only, no devtools hooks in production.
    __VUE_I18N_FULL_INSTALL__: true,
    __VUE_I18N_LEGACY_API__: false,
    __INTLIFY_PROD_DEVTOOLS__: false,
  },
  server: {
    proxy: {
      // changeOrigin stays false: the backend checks Origin/Host against localhost:5173.
      '/api': { target: apiUrl, changeOrigin: false },
      '/ws': { target: wsUrl, ws: true, changeOrigin: false },
    },
  },
})
