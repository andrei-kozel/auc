/**
 * Cloudflare Turnstile (PD5-14, m5-design §6.1): the script is loaded only when a report or
 * privacy form opens, once per page. The CSP allows `https://challenges.cloudflare.com` in
 * `script-src` and `frame-src` for this.
 */

export const turnstileScript =
  'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit'

export interface TurnstileOptions {
  sitekey: string
  callback: (token: string) => void
  'expired-callback'?: () => void
  'error-callback'?: () => void
  theme?: 'auto' | 'light' | 'dark'
  language?: string
  size?: 'normal' | 'flexible' | 'compact'
}

export interface TurnstileApi {
  render: (container: HTMLElement, options: TurnstileOptions) => string | undefined
  reset: (widgetId?: string) => void
  remove: (widgetId?: string) => void
}

declare global {
  interface Window {
    turnstile?: TurnstileApi
  }
}

/** How long to wait for the Turnstile script before failing so the form offers Retry (ms). */
export const turnstileTimeout = { ms: 15_000 }

let loading: Promise<TurnstileApi> | undefined

/** The Turnstile API, loading its script on first use. A failed or timed-out load can be retried. */
export function loadTurnstile(): Promise<TurnstileApi> {
  if (window.turnstile) return Promise.resolve(window.turnstile)
  loading ??= new Promise<TurnstileApi>((resolve, reject) => {
    const script = document.createElement('script')
    script.src = turnstileScript
    script.async = true
    let settled = false
    const cleanup = () => {
      clearTimeout(timer)
      script.onload = null
      script.onerror = null
    }
    const fail = (message: string) => {
      if (settled) return
      settled = true
      cleanup()
      script.remove()
      reject(new Error(message))
    }
    const timer = setTimeout(() => fail('Turnstile timed out'), turnstileTimeout.ms)
    script.onload = () => {
      if (settled) return
      if (window.turnstile) {
        settled = true
        cleanup()
        resolve(window.turnstile)
      } else {
        fail('Turnstile did not start')
      }
    }
    script.onerror = () => fail('Turnstile could not be loaded')
    document.head.appendChild(script)
  }).catch((error: unknown) => {
    loading = undefined
    throw error
  })
  return loading
}

/** Tests: forget the loaded script. */
export function resetTurnstileForTests() {
  loading = undefined
}
