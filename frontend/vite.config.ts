import { fileURLToPath, URL } from 'node:url'

import { defineConfig, type Plugin } from 'vite'
import vue from '@vitejs/plugin-vue'
import vueDevTools from 'vite-plugin-vue-devtools'

// Backend for the dev-server proxy. Override when 8080 is taken: AUC_API_URL=http://localhost:8081
const apiUrl = process.env.AUC_API_URL ?? 'http://localhost:8080'
const wsUrl = apiUrl.replace(/^http/, 'ws')

/**
 * Content Security Policy for production builds (m2-design §8.3, security.md). `img-src https:`
 * lets the streamer's centre image come from any https host; `frame-ancestors` needs the HTTP
 * header (Caddy). Not in dev: Vite's client needs inline scripts and HMR sockets there.
 * Cloudflare Turnstile (report and privacy forms, m5-design §6.1) needs its script and frame
 * from `challenges.cloudflare.com`; the script is loaded only when such a form opens.
 */
const turnstileOrigin = 'https://challenges.cloudflare.com'

export const contentSecurityPolicy = [
  "default-src 'self'",
  "img-src 'self' data: https:",
  "connect-src 'self'",
  `script-src 'self' ${turnstileOrigin}`,
  `frame-src ${turnstileOrigin}`,
  "style-src 'self'",
  "font-src 'self'",
  "object-src 'none'",
  "base-uri 'self'",
  "form-action 'self'",
].join('; ')

function csp(): Plugin {
  return {
    name: 'auc-csp',
    apply: 'build',
    transformIndexHtml: () => [
      {
        tag: 'meta',
        attrs: { 'http-equiv': 'Content-Security-Policy', content: contentSecurityPolicy },
        injectTo: 'head-prepend',
      },
    ],
  }
}

/**
 * Dev only: the admin host (`admin.localhost:5173`, m5-design §9.4) gets `admin.html` for its
 * page loads; modules, assets and `/admin/api` pass through.
 */
function adminHost(): Plugin {
  return {
    name: 'auc-admin-host',
    apply: 'serve',
    configureServer(server) {
      server.middlewares.use((req, _res, next) => {
        const host = req.headers.host ?? ''
        const accept = req.headers.accept ?? ''
        if (
          host.startsWith('admin.') &&
          req.method === 'GET' &&
          accept.includes('text/html') &&
          !req.url?.startsWith('/admin/api/')
        ) {
          req.url = '/admin.html'
        }
        next()
      })
    },
  }
}

// https://vite.dev/config/
export default defineConfig({
  plugins: [vue(), vueDevTools(), csp(), adminHost()],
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
  build: {
    // dist/.vite/manifest.json: read by scripts/check-public-budget.mjs (m5-design §10.1).
    manifest: true,
    // Vite 8's name for rollupOptions.
    rolldownOptions: {
      // The admin SPA is its own entry; Caddy serves admin.html on the admin host only.
      input: {
        main: fileURLToPath(new URL('./index.html', import.meta.url)),
        admin: fileURLToPath(new URL('./admin.html', import.meta.url)),
      },
      // The list of shared components only passes them on. Told so, a page loads the ones it uses;
      // otherwise every viewer of a public page loads the board's as well.
      treeshake: {
        moduleSideEffects: [
          { test: /[\\/]src[\\/]shared[\\/]ui[\\/]index\.ts$/, sideEffects: false },
        ],
      },
      output: {
        codeSplitting: {
          groups: [
            // The public pages (/@handle…) in one route-level chunk, so their weight is known
            // and budgeted (m5-design §9.2): entry + public + CSS ≤ 150 KB gzip. Only the
            // feature's own modules: with their dependencies the group would swallow Vue and
            // the entry would load it on every page.
            {
              name: 'public',
              test: /[\\/]src[\\/]features[\\/]public[\\/]/,
              includeDependenciesRecursively: false,
            },
            // Shared components in two files: what only the signed-in pages use, and the rest,
            // which the public pages load too.
            {
              name: 'ui-app',
              test: /[\\/]src[\\/]shared[\\/]ui[\\/]components[\\/]A(ButtonRow|Card|Checkbox|FilePicker|Menu|Score|Segmented|Slider|StatusPill|Stepper|Switch|Table|Tooltip)[\\/]/,
              includeDependenciesRecursively: false,
            },
            {
              name: 'ui',
              test: /[\\/]src[\\/]shared[\\/]ui[\\/]components[\\/]/,
              includeDependenciesRecursively: false,
            },
          ],
        },
      },
    },
  },
  server: {
    allowedHosts: ['admin.localhost'],
    proxy: {
      // The admin API on the admin host (the backend checks Host against ADMIN_BASE_URL).
      '/admin/api': { target: apiUrl, changeOrigin: false },
      // changeOrigin stays false: the backend checks Origin/Host against localhost:5173.
      '/api': { target: apiUrl, changeOrigin: false },
      '/ws': { target: wsUrl, ws: true, changeOrigin: false },
    },
  },
})
