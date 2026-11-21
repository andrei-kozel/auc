import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { Component } from 'vue'
import { createAppI18n, type Locale } from '@/shared/i18n'
import { useAuthStore } from '@/features/auth/store'
import type { Me } from '@/shared/api/generated/dto'

const Stub = { template: '<div />' }

/** Mounts a routed view at `path` with Pinia, i18n and a memory router (no guards). */
export async function mountView(
  component: Component,
  path: string,
  options: {
    me?: Me | null
    locale?: Locale
    props?: Record<string, unknown>
    /** Attach to the document (focus tests). */
    attach?: boolean
  } = {},
) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const auth = useAuthStore()
  if (options.me) auth.$patch({ me: options.me, status: 'authenticated' })
  else if (options.me === null) auth.$patch({ me: null, status: 'anonymous' })

  const i18n = createAppI18n(options.locale ?? 'en')
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: Stub },
      { path: '/login', component: Stub },
      { path: '/onboarding/handle', component: Stub },
      { path: '/history/:id', name: 'history-result', component: Stub },
      { path: '/:rest(.*)*', component: Stub },
    ],
  })
  await router.push(path)
  await router.isReady()
  const wrapper = mount(component, {
    props: options.props,
    ...(options.attach
      ? { attachTo: document.body.appendChild(document.createElement('div')) }
      : {}),
    global: { plugins: [pinia, i18n, router] },
  })
  return { wrapper, router, auth, i18n }
}
