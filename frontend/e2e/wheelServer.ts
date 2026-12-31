/**
 * A stand-in for the auction server that plays wheel games: commands move one shared state, and
 * every page attached to it (tabs, a refresh) follows that state over its socket.
 */
import type { Page, WebSocketRoute } from '@playwright/test'
import type { AuctionState, CommandPayloads, LiveEvent } from '@/shared/api/contract'
import {
  MsgEvents,
  MsgHello,
  MsgPing,
  MsgPong,
  MsgSnapshot,
  MsgSubscribe,
  type ClientMessage,
} from '@/shared/api/generated/realtime'
import { spin as buildSpin } from '@/features/auction/__fixtures__/builders'
import { gameSim, type GameSim } from '@/features/wheel/__fixtures__/gameSim'
import { mockApi, type ApiRoutes } from './mockApi'

type StateOp = LiveEvent['ops'][number]

export interface WheelServer {
  readonly state: AuctionState
  /** Accepted commands, in order. */
  readonly commands: string[]
  attach: (page: Page) => Promise<void>
}

export function wheelServer(options: {
  state: AuctionState
  routes: ApiRoutes
  /** The lots the rounds (or the spins without a game) hit, in order. */
  hits: string[]
  roundMs?: number
}): WheelServer {
  const { routes, hits, roundMs = 600 } = options
  const state = structuredClone(options.state)
  const auctionId = state.auction.id
  const sockets = new Set<WebSocketRoute>()
  const commands: string[] = []
  let sim: GameSim | undefined

  const send = (ws: WebSocketRoute, message: object) => ws.send(JSON.stringify(message))
  function push(type: string, ...ops: StateOp[]) {
    const event = {
      seq: state.seq,
      type,
      at: new Date().toISOString(),
      actor: { kind: 'streamer' },
      ops,
    } as LiveEvent
    for (const ws of sockets) send(ws, { type: MsgEvents, auctionId, events: [event] })
  }

  /** Runs a command; a string is the code it is refused with. */
  function run(type: string, payload: unknown): string | undefined {
    const turning = state.spin && Date.now() < state.spin.startAtMs + state.spin.durationMs
    if (type === 'wheel.start') {
      const { format, group } = payload as CommandPayloads['wheel.start']
      const slots = state.lots
        .filter((lot) => !state.wheelOut.includes(lot.id))
        .map((lot) => ({ key: lot.id, weight: lot.effective }))
      sim = gameSim({ format, group, slots, id: `g-${state.seq}` })
      state.game = sim.game
      state.seq += 1
      push('WheelGameStarted', { op: 'game', game: sim.game })
      return undefined
    }
    if (type === 'wheel.spin') {
      if (turning) return 'spin_in_progress'
      const { game } = payload as { game?: string }
      const hit = hits.shift()
      if (!game && hit) {
        const at = state.lots.findIndex((lot) => lot.id === hit)
        const before = state.lots.slice(0, at).reduce((sum, lot) => sum + lot.effective, 0)
        state.seq += 1
        state.spin = buildSpin(state.lots, before, {
          seq: state.seq,
          startAtMs: Date.now() + 50,
          durationMs: roundMs,
        })
        push('WheelSpun', { op: 'spin', spin: state.spin })
        return undefined
      }
      if (!sim || game !== state.game?.id || !hit) return 'spin_stale'
      state.seq += 1
      const before = sim.game.out.length
      const played = sim.play(hit, {
        seq: state.seq,
        startAtMs: Date.now() + 50,
        durationMs: roundMs,
      })
      state.game = played.game
      state.spin = played.spin
      const { left, round } = played.game
      // The op names only those that left in this round.
      const out = played.game.out.slice(before)
      push(
        'WheelSpun',
        { op: 'game.round', round: { left, out, round } },
        { op: 'spin', spin: played.spin },
      )
      return undefined
    }
    if (type === 'wheel.exclude') {
      const { lotId, out } = payload as { lotId: string; out: boolean }
      state.wheelOut = state.wheelOut.filter((id) => id !== lotId)
      if (out) state.wheelOut.push(lotId)
      state.seq += 1
      push('WheelLotExcluded', { op: 'wheel.out', lotIds: [...state.wheelOut] })
      return undefined
    }
    if (type === 'wheel.confirm') {
      state.seq += 1
      return undefined
    }
    return 'invalid'
  }

  return {
    state,
    commands,
    async attach(page) {
      await mockApi(page, routes)
      await page.route(
        (url) => url.pathname === `/api/v1/auctions/${auctionId}/commands`,
        (route) => {
          const { type, payload } = route.request().postDataJSON() as {
            type: string
            payload: unknown
          }
          const refused = run(type, payload)
          if (refused) return route.fulfill({ status: 409, json: { code: refused, message: '' } })
          commands.push(type)
          return route.fulfill({ json: { seq: state.seq, firstSeq: state.seq } })
        },
      )
      await page.routeWebSocket(/\/ws$/, (ws) => {
        ws.onClose(() => sockets.delete(ws))
        ws.onMessage((data) => {
          const message = JSON.parse(String(data)) as ClientMessage
          if (message.type === MsgPing) send(ws, { type: MsgPong })
          if (message.type !== MsgSubscribe || message.auctionId !== auctionId) return
          send(ws, { type: MsgSnapshot, auctionId, seq: state.seq, state })
          sockets.add(ws)
        })
        send(ws, { type: MsgHello, serverTime: Date.now(), heartbeatMs: 30_000 })
      })
    },
  }
}
