import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { Component } from 'vue'
import { createAppI18n, type Locale } from '@/shared/i18n'
import { routes } from '@/router/routes'

/** Mounts a public view at `path` with the app's real routes (named links resolve). */
export async function mountPublic(
  component: Component,
  path: string,
  props: Record<string, unknown>,
  options: { locale?: Locale } = {},
) {
  setActivePinia(createPinia())
  const router = createRouter({ history: createMemoryHistory(), routes })
  await router.push(path)
  await router.isReady()
  const wrapper = mount(component, {
    props,
    global: { plugins: [router, createAppI18n(options.locale ?? 'en')] },
  })
  return { wrapper, router }
}
