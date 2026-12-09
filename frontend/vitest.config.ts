import { fileURLToPath } from 'node:url'
import { mergeConfig, defineConfig, configDefaults } from 'vitest/config'
import viteConfig from './vite.config.ts'

export default mergeConfig(
  viteConfig,
  defineConfig({
    test: {
      environment: 'jsdom',
      exclude: [...configDefaults.exclude, 'e2e/**'],
      // Both languages' messages (the app loads one at a time).
      setupFiles: ['src/__tests__/setupI18n.ts'],
      root: fileURLToPath(new URL('./', import.meta.url)),
    },
  }),
)
