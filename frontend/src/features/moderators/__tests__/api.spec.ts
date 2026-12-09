import { afterEach, describe, expect, it, vi } from 'vitest'
import { json, mockApi, noContent } from '@/__tests__/fetchMock'
import {
  leaveStreamer,
  listModerating,
  moderatorImportUrl,
  removeModerator,
  updateModerator,
} from '../api'

afterEach(() => vi.unstubAllGlobals())

describe('moderators api (M4-02)', () => {
  it('moderatorImportUrl is the start URL with an encoded returnTo, Settings by default', () => {
    expect(moderatorImportUrl()).toBe(
      '/api/v1/moderators/twitch/import?returnTo=%2Fsettings%23moderators',
    )
    expect(moderatorImportUrl('/a?b=1')).toBe(
      '/api/v1/moderators/twitch/import?returnTo=%2Fa%3Fb%3D1',
    )
  })

  it('updateModerator PUTs the body to the grant', async () => {
    const moderator = { id: 'g 1', version: 2 }
    const { requests } = mockApi({
      'PUT /api/v1/moderators/g%201': () => json(200, moderator),
    })
    const body = { version: 1, preset: 'custom', permissions: ['placeBids'] }
    await expect(updateModerator('g 1', body)).resolves.toEqual(moderator)
    expect(requests[0]!.body).toEqual(body)
  })

  it('removeModerator DELETEs the grant', async () => {
    const { requests } = mockApi({ 'DELETE /api/v1/moderators/g1': noContent })
    await removeModerator('g1')
    expect(requests).toHaveLength(1)
  })

  it('listModerating GETs the streamers the user moderates', async () => {
    mockApi({ 'GET /api/v1/moderating': () => json(200, { items: [] }) })
    await expect(listModerating()).resolves.toEqual({ items: [] })
  })

  it('leaveStreamer DELETEs the moderating entry', async () => {
    const { requests } = mockApi({ 'DELETE /api/v1/moderating/s1': noContent })
    await leaveStreamer('s1')
    expect(requests).toHaveLength(1)
  })
})
