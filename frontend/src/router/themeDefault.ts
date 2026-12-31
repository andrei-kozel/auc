import type { RouteLocationNormalized, Router } from 'vue-router'
import { setDefaultThemePreference, type ThemePreference } from '@/shared/ui/composables/useTheme'

/**
 * The theme of someone who has not chosen one: public pages follow the device's
 * `prefers-color-scheme`, the signed-in app is dark (docs/design-system.md, "Theming").
 */
export function themeDefaultFor(route: Pick<RouteLocationNormalized, 'meta'>): ThemePreference {
  return route.meta.public === true ? 'system' : 'dark'
}

/** Applies `themeDefaultFor` with every completed navigation, so theme and page change at once. */
export function followThemeDefault(router: Router): void {
  router.afterEach((to, _from, failure) => {
    if (!failure) setDefaultThemePreference(themeDefaultFor(to))
  })
}
