import { onBeforeUnmount, watchEffect } from 'vue'

const defaultTitle = 'auc'

/**
 * Document title and `robots` for a public page. `/@handle` stays indexable; a private page adds
 * `noindex` client-side (m5-design §9.2). Both are restored when the page unmounts.
 */
export function usePageMeta(meta: { title: () => string; noindex: () => boolean }): void {
  let robots: HTMLMetaElement | null = null

  watchEffect(() => {
    const title = meta.title()
    document.title = title ? `${title} · ${defaultTitle}` : defaultTitle
    if (meta.noindex()) {
      if (!robots) {
        robots = document.createElement('meta')
        robots.name = 'robots'
        robots.content = 'noindex'
        document.head.appendChild(robots)
      }
    } else {
      robots?.remove()
      robots = null
    }
  })

  onBeforeUnmount(() => {
    document.title = defaultTitle
    robots?.remove()
    robots = null
  })
}
