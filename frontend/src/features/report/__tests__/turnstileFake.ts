import { vi } from 'vitest'
import type { TurnstileApi, TurnstileOptions } from '../turnstile'
import { resetTurnstileForTests } from '../turnstile'
import { resetPublicConfigForTests } from '../config'

/** A Turnstile that passes at once with `token`, as the real widget calls `callback`. */
export function fakeTurnstile(token = 'tok-1') {
  let options: TurnstileOptions | undefined
  const api = {
    render: vi.fn<TurnstileApi['render']>((_el, opts) => {
      options = opts
      opts.callback(token)
      return 'w1'
    }),
    reset: vi.fn<TurnstileApi['reset']>(() => options?.callback(`${token}-again`)),
    remove: vi.fn<TurnstileApi['remove']>(),
  } satisfies TurnstileApi
  window.turnstile = api
  return api
}

/** Forget the loaded script, the fake and the cached config between tests. */
export function resetReportForTests() {
  delete window.turnstile
  resetTurnstileForTests()
  resetPublicConfigForTests()
  for (const script of document.head.querySelectorAll('script')) script.remove()
}
