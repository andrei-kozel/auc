import { defineConfig, devices } from '@playwright/test'

/**
 * Browser checks with a mocked API (M5-12, m5-design §10.2): `npm run test:e2e`. They run on
 * the production build (its CSP included) served by `vite preview`, so no backend is needed.
 * First time: `npx playwright install chromium --only-shell`.
 */
const port = Number(process.env.E2E_PORT ?? 5176)
const { defaultBrowserType: _browser, viewport: _viewport, ...phone } = devices['Pixel 7']
void _browser
void _viewport

export default defineConfig({
  testDir: './e2e',
  outputDir: './e2e-results',
  tsconfig: './tsconfig.e2e.json',
  fullyParallel: true,
  forbidOnly: Boolean(process.env.CI),
  retries: 0,
  workers: 2,
  reporter: process.env.CI ? [['list'], ['github']] : 'list',
  use: {
    ...phone,
    browserName: 'chromium',
    baseURL: `http://localhost:${port}`,
    viewport: { width: 360, height: 740 },
    contextOptions: { reducedMotion: 'reduce' },
  },
  projects: [
    { name: 'en', use: { locale: 'en-GB' } },
    // Russian text is longer: most things that overflow do so here first.
    // Tests that set their own language, or cover pages that have only English, run once.
    { name: 'ru', use: { locale: 'ru-RU' }, grepInvert: /@english/ },
  ],
  webServer: {
    command: `npm run build-only -- --logLevel warn && npm run preview -- --port ${port} --strictPort`,
    port,
    // Never test a build that is not this checkout's.
    reuseExistingServer: false,
    timeout: 120_000,
  },
})
