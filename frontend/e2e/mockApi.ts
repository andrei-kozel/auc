import type { Page } from '@playwright/test'
import {
  MsgHello,
  MsgPing,
  MsgPong,
  MsgSnapshot,
  MsgSubscribe,
  type ClientMessage,
  type ServerMessage,
} from '@/shared/api/generated/realtime'
import type { AuctionState } from '@/shared/api/generated/dto'

/** `METHOD /path` (without the query) → the JSON body of a 200. */
export type ApiRoutes = Record<string, unknown>

export interface MockedApi {
  /** Requests nobody mocked: they got a 501, and the test should fail on them. */
  readonly unmocked: string[]
}

/** The Turnstile script's stand-in: draws a box of the real widget's size and passes at once. */
const turnstileStub = `window.turnstile = {
  render(el, options) {
    const compact = options.size === 'compact'
    el.style.height = compact ? '140px' : '65px'
    el.style.minWidth = compact ? '150px' : '300px'
    setTimeout(() => options.callback('token'))
    return 'w'
  },
  reset() {},
  remove() {},
}`

/** Answers every API call of the page from `routes` and blocks everything outside the build. */
export async function mockApi(page: Page, routes: ApiRoutes): Promise<MockedApi> {
  const unmocked: string[] = []
  await page.route(
    (url) => /^\/(admin\/)?api\//.test(url.pathname),
    (route) => {
      const request = route.request()
      const key = `${request.method()} ${new URL(request.url()).pathname}`
      if (key in routes) return route.fulfill({ json: routes[key] })
      unmocked.push(key)
      return route.fulfill({ status: 501, json: { code: 'not_mocked', message: key } })
    },
  )
  await page.route('https://challenges.cloudflare.com/**', (route) =>
    route.fulfill({ contentType: 'text/javascript', body: turnstileStub }),
  )
  return { unmocked }
}

/** The realtime socket: `hello`, then the snapshot of whatever auction the page follows. */
export async function mockRealtime(
  page: Page,
  serverTime: number,
  states: Record<string, AuctionState> = {},
): Promise<void> {
  await page.routeWebSocket(/\/ws$/, (ws) => {
    const send = (message: ServerMessage) => ws.send(JSON.stringify(message))
    ws.onMessage((data) => {
      const message = JSON.parse(String(data)) as ClientMessage
      if (message.type === MsgPing) send({ type: MsgPong })
      const state = message.auctionId ? states[message.auctionId] : undefined
      if (message.type === MsgSubscribe && state) {
        send({ type: MsgSnapshot, auctionId: state.auction.id, seq: state.seq, state })
      }
    })
    send({ type: MsgHello, serverTime, heartbeatMs: 30_000 })
  })
}

/** `vite preview` knows one SPA; on the admin host Caddy serves admin.html for every page. */
export async function serveAdminHtml(page: Page): Promise<void> {
  await page.route(
    () => true,
    async (route) => {
      if (route.request().resourceType() !== 'document') return route.fallback()
      const url = new URL('/admin.html', route.request().url()).href
      return route.fulfill({ response: await route.fetch({ url }) })
    },
  )
}
