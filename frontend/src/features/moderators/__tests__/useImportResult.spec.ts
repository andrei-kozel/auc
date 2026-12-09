import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { defineComponent } from 'vue'
import { useToast } from '@/shared/ui'
import { json, lastOf, mockApi } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import { disposeStores } from '@/__tests__/pinia'
import type { Me } from '@/shared/api/generated/dto'
import type { Locale } from '@/shared/i18n'
import { useModeratorsStore } from '../store'
import { useImportResult } from '../useImportResult'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

/** What App.vue does, without the rest of the app. */
const Host = defineComponent({
  setup() {
    useImportResult()
    return {}
  },
  template: '<div />',
})

afterEach(() => {
  disposeStores()
  vi.unstubAllGlobals()
  useToast().clearAll()
})

async function visit(path: string, locale?: Locale) {
  const result = await mountView(Host, path, { me, locale })
  await flushPromises()
  return result
}

const last = () => lastOf(useToast().toasts)

describe('Twitch moderator import result', () => {
  it('names the three numbers and leaves the address, keeping the hash', async () => {
    mockApi({})
    const { router } = await visit('/settings?imported=2&pending=3&skipped=1#moderators')
    expect(last()).toMatchObject({
      message: '2 added, 3 will join when they first log in, 1 already on your team.',
      tone: 'success',
    })
    expect(router.currentRoute.value.fullPath).toBe('/settings#moderators')
  })

  it('omits the zero parts', async () => {
    mockApi({})
    await visit('/settings?imported=0&pending=4&skipped=0')
    expect(last()?.message).toBe('4 will join when they first log in.')
  })

  it('all zero is neutral', async () => {
    mockApi({})
    await visit('/settings?imported=0&pending=0&skipped=0')
    expect(last()).toMatchObject({ message: 'No new moderators to import.', tone: 'neutral' })
  })

  it('truncated and gone add their notes', async () => {
    mockApi({})
    await visit('/settings?imported=1&pending=0&skipped=0&truncated=1&gone=2')
    expect(last()?.message).toBe(
      '1 added. Only the first 1,000 were imported. 2 are no longer moderators on Twitch and were kept.',
    )
  })

  it('only skipped is neutral', async () => {
    mockApi({})
    await visit('/settings?imported=0&pending=0&skipped=3')
    expect(last()).toMatchObject({ message: '3 already on your team.', tone: 'neutral' })
  })

  it('names the people the limit blocked apart from pending', async () => {
    mockApi({})
    await visit('/settings?imported=1&pending=2&skipped=0&limited=3')
    expect(last()).toMatchObject({
      message:
        '1 added, 2 will join when they first log in. 3 couldn’t be added: your moderator limit is reached.',
      tone: 'success',
    })
  })

  it('only limited is one neutral sentence', async () => {
    mockApi({})
    const { router } = await visit('/settings?imported=0&pending=0&skipped=0&limited=1#moderators')
    expect(last()).toMatchObject({
      message: '1 couldn’t be added: your moderator limit is reached.',
      tone: 'neutral',
    })
    expect(router.currentRoute.value.fullPath).toBe('/settings#moderators')
  })

  it.each([
    [1, 'Не удалось добавить 1 модератора: достигнут лимит модераторов.'],
    [3, 'Не удалось добавить 3 модераторов: достигнут лимит модераторов.'],
    [5, 'Не удалось добавить 5 модераторов: достигнут лимит модераторов.'],
    [21, 'Не удалось добавить 21 модератора: достигнут лимит модераторов.'],
  ])('ru limited plural for %i', async (n, message) => {
    mockApi({})
    await visit(`/settings?imported=0&pending=0&skipped=0&limited=${n}`, 'ru')
    expect(last()?.message).toBe(message)
  })

  it.each([
    ['cancelled', 'Import cancelled. Nothing was changed.'],
    ['wrong_account', 'Log in to Twitch with your channel’s account and try again.'],
    ['missing_scopes', 'Allow access to your channel’s moderator list on Twitch and try again.'],
    ['twitch_unavailable', 'Twitch is not available right now. Try again later.'],
    ['expired', 'The import took too long. Start it again.'],
    ['failed', 'Could not import moderators. Try again.'],
    ['rate_limited', 'Too many attempts. Try again in a minute.'],
    ['handle_required', 'Set your channel handle first.'],
    ['nonsense', 'Could not import moderators. Try again.'],
  ])('error %s', async (code, message) => {
    mockApi({})
    const { router } = await visit(`/settings?import_error=${code}&x=1#moderators`)
    expect(last()).toMatchObject({ message, tone: 'danger' })
    expect(router.currentRoute.value.fullPath).toBe('/settings?x=1#moderators')
  })

  it('reloads the moderators when they were already loaded', async () => {
    const { requests } = mockApi({
      'GET /api/v1/moderators': () => json(200, { limit: 2, items: [], invites: [] }),
    })
    const { router } = await visit('/settings')
    const store = useModeratorsStore()
    await store.load()
    requests.length = 0
    await router.push('/settings?imported=1&pending=0&skipped=0')
    await flushPromises()
    expect(requests.map((r) => r.url)).toEqual(['/api/v1/moderators'])
  })

  it('does not load the moderators when the page never did', async () => {
    const { requests } = mockApi({})
    await visit('/settings?imported=1&pending=0&skipped=0')
    expect(requests).toHaveLength(0)
  })

  it.each([
    [1, 1, '1 добавлен, 1 присоединится при первом входе, 1 уже в вашей команде.'],
    [2, 2, '2 добавлены, 2 присоединятся при первом входе, 1 уже в вашей команде.'],
    [5, 5, '5 добавлено, 5 присоединятся при первом входе, 1 уже в вашей команде.'],
  ])('ru plurals for %i', async (imported, pending, message) => {
    mockApi({})
    await visit(`/settings?imported=${imported}&pending=${pending}&skipped=1`, 'ru')
    expect(last()?.message).toBe(message)
  })

  it('en gone is singular for 1', async () => {
    mockApi({})
    await visit('/settings?imported=0&pending=0&skipped=0&gone=1')
    expect(last()?.message).toBe(
      'No new moderators to import. 1 is no longer a moderator on Twitch and was kept.',
    )
  })

  it('an array-valued import_error is still an error', async () => {
    mockApi({})
    await visit('/settings?import_error=cancelled&import_error=failed')
    expect(last()).toMatchObject({
      message: 'Import cancelled. Nothing was changed.',
      tone: 'danger',
    })
  })

  it('speaks Russian', async () => {
    mockApi({})
    await visit('/settings?import_error=wrong_account', 'ru')
    expect(last()?.message).toBe(
      'Войдите в Twitch под аккаунтом вашего канала и попробуйте ещё раз.',
    )
  })
})
