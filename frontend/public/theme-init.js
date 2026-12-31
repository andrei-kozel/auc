/*
 * The theme before the first paint (docs/design-system.md, "Theming"): without it a page that
 * does not end up dark would flash the dark background of index.html. A separate blocking file
 * because the CSP allows no inline scripts. It only reads; the app's useTheme.ts takes over.
 *
 * Same keys and rules as src/shared/ui/composables/useTheme.ts and src/router/routes.ts (the
 * routes with `meta.public`); src/router/__tests__/themeDefault.spec.ts checks that they agree.
 */
;(function () {
  var root = document.documentElement
  var publicPage =
    /^\/(@[a-z0-9_]{3,25}(\/live|\/auctions\/[^/]+)?|privacy(\/status)?)\/?$/i.test(
      location.pathname,
    )
  function read(key) {
    try {
      return localStorage.getItem(key)
    } catch {
      return null
    }
  }
  var theme = read('auc.theme')
  if (theme !== 'dark' && theme !== 'light' && theme !== 'system') {
    theme = publicPage ? 'system' : 'dark'
  }
  if (theme === 'system') {
    theme = matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark'
  }
  root.setAttribute('data-theme', theme)
  var palette = read('auc.palette')
  if (palette === 'caesar' || palette === 'stratos') root.setAttribute('data-palette', palette)
})()
