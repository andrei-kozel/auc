import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json, lastOf, mockApi, type Handler } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import { disposeStores } from '@/__tests__/pinia'
import { setRealtimeClient } from '@/shared/api/ws'
import type { TwitchRewards, TwitchRewardsWrite } from '@/shared/api/contract'
import type { Me } from '@/shared/api/generated/dto'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'
import RewardsEditor from '../components/RewardsEditor.vue'
import { rewardSet } from '../__fixtures__/integrations'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

beforeEach(() => {
  setRealtimeClient(createFakeRealtime())
})

afterEach(() => {
  disposeStores()
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
  useToast().clearAll()
  document.body.innerHTML = ''
})

async function mountEditor(routes: Record<string, Handler> = {}, set: TwitchRewards = rewardSet()) {
  const api = mockApi({
    'GET /api/v1/integrations/twitch/rewards': () => json(200, set),
    ...routes,
  })
  const { wrapper } = await mountView(RewardsEditor, '/settings', { me })
  await flushPromises()
  return { wrapper, api }
}

const titles = (wrapper: VueWrapper) =>
  wrapper.findAll('[data-test="rewards-title"]').map((el) => el.text())

describe('RewardsEditor (M3-02)', () => {
  it('shows the default set with live title previews and counters', async () => {
    const { wrapper } = await mountEditor()
    expect(titles(wrapper)).toEqual(['Auction 100', 'Auction 500', 'Auction 1000', 'Auction 5000'])
    expect(wrapper.get('[data-test="rewards-title-count"]').text()).toBe('11/45')
    expect(wrapper.findAll('[data-test="rewards-state"]').map((b) => b.text())).toEqual([
      'On Twitch',
      'On Twitch',
      'On Twitch',
      'On Twitch',
    ])

    await wrapper.get('input[data-test="rewards-prefix"]').setValue('Ставка')
    expect(titles(wrapper)[0]).toBe('Ставка 100')
    expect(wrapper.get('[data-test="rewards-title-count"]').text()).toBe('10/45')
  })

  it('refuses a too-long prefix before saving (nothing is sent)', async () => {
    const { wrapper, api } = await mountEditor()
    await wrapper.get('input[data-test="rewards-prefix"]').setValue('x'.repeat(41))
    await wrapper.get('[data-test="rewards-save"]').trigger('submit')
    await flushPromises()
    expect(api.requests.some((r) => r.method === 'PUT')).toBe(false)
    expect(wrapper.text()).toContain('At most 30 characters.')
    expect(lastOf(useToast().toasts)?.message).toBe('Fix the highlighted fields first.')
  })

  it('adds a reward, applies one colour to all and saves with the version', async () => {
    let body: TwitchRewardsWrite | undefined
    const { wrapper } = await mountEditor({
      'PUT /api/v1/integrations/twitch/rewards': (r) => {
        body = r.body as TwitchRewardsWrite
        return json(200, {
          ...rewardSet({ version: 2 }),
          rewards: body.rewards.map((spec) => ({
            ...spec,
            title: `Auction ${spec.cost}`,
            state: spec.cost === 10000 ? 'error' : 'ok',
            errorCode: spec.cost === 10000 ? 'title_taken' : undefined,
            enabled: true,
            paused: true,
          })),
        })
      },
    })
    await wrapper.get('[data-test="rewards-add"]').trigger('click')
    expect(titles(wrapper)).toHaveLength(5)
    expect(titles(wrapper)[4]).toBe('Auction 10000')
    await wrapper.get('[data-test="rewards-color-all"]').setValue('#ff0000')
    await wrapper.get('[data-test="rewards-apply-color"]').trigger('click')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(body).toEqual({
      version: 1,
      prefix: 'Auction',
      inputRequired: true,
      prompt: 'Write the lot name',
      bindToTimer: true,
      rewards: [100, 500, 1000, 5000, 10000].map((cost) => ({ cost, color: '#FF0000' })),
    })
    // The server's per-row error shows next to that row.
    const errors = wrapper.findAll('[data-test="rewards-row-error"]')
    expect(errors).toHaveLength(1)
    expect(errors[0]?.text()).toBe('Another reward on your channel already has this title.')
    expect(lastOf(useToast().toasts)?.message).toBe('Saved, but some rewards need attention.')
  })

  it('flags duplicate costs on both rows', async () => {
    const { wrapper } = await mountEditor()
    const costs = wrapper.findAll('input[data-test="rewards-cost"]')
    await costs[1]?.setValue('100')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    const rows = wrapper.findAll('[data-test="rewards-row"]')
    expect(rows[0]?.text()).toContain('Two rewards can’t have the same cost.')
    expect(rows[1]?.text()).toContain('Two rewards can’t have the same cost.')
  })

  it('a 409 conflict reloads the latest set and says so', async () => {
    let version = 1
    const { wrapper } = await mountEditor({
      'GET /api/v1/integrations/twitch/rewards': () =>
        json(200, rewardSet({ version, prefix: version > 1 ? 'Bid' : 'Auction' })),
      'PUT /api/v1/integrations/twitch/rewards': () => {
        version = 2
        return json(409, { code: 'conflict', message: 'x', seq: 2 })
      },
    })
    await wrapper.get('input[data-test="rewards-prefix"]').setValue('Mine')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(titles(wrapper)[0]).toBe('Bid 100')
    expect(lastOf(useToast().toasts)?.message).toBe(
      'The rewards were changed elsewhere. The latest version is shown.',
    )
  })

  it('requires a prompt while a message is required, and counts it in characters', async () => {
    const { wrapper, api } = await mountEditor()
    const prompt = wrapper.get('input[data-test="rewards-prompt"]')
    expect(prompt.attributes('maxlength')).toBeUndefined()
    await prompt.setValue('🎮🎮')
    expect(wrapper.text()).toContain('2/200')
    await prompt.setValue(' ')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('Enter the prompt viewers see.')
    expect(api.requests.some((r) => r.method === 'PUT')).toBe(false)
    // Without the message requirement an empty prompt is fine.
    await wrapper.get('[data-test="rewards-input-required"] button').trigger('click')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).not.toContain('Enter the prompt viewers see.')
  })

  it('a server error belongs to its cost: editing the cost leaves it behind', async () => {
    const set = rewardSet()
    set.rewards[1] = { ...set.rewards[1]!, state: 'error', errorCode: 'title_taken' }
    const { wrapper } = await mountEditor({}, set)
    expect(wrapper.findAll('[data-test="rewards-row-error"]')).toHaveLength(1)
    const rows = wrapper.findAll('[data-test="rewards-row"]')
    await rows[1]?.get('input[data-test="rewards-cost"]').setValue('750')
    expect(wrapper.findAll('[data-test="rewards-row-error"]')).toHaveLength(0)
    expect(rows[1]?.get('[data-test="rewards-state"]').text()).toBe('Not saved yet')
  })

  it('a 409 whose reload fails keeps the edits instead of showing the old set (review L27)', async () => {
    let gets = 0
    const { wrapper, api } = await mountEditor({
      'GET /api/v1/integrations/twitch/rewards': () =>
        ++gets === 1 ? json(200, rewardSet()) : json(503, { code: 'unavailable', message: 'x' }),
      'PUT /api/v1/integrations/twitch/rewards': () =>
        json(409, { code: 'conflict', message: 'x', seq: 2 }),
    })
    await wrapper.get('input[data-test="rewards-prefix"]').setValue('Mine')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(titles(wrapper)[0]).toBe('Mine 100')
    expect(lastOf(useToast().toasts)?.message).toBe(
      'The rewards were changed elsewhere, and the latest version couldn’t be loaded. Your edits are kept: try Save again.',
    )
    expect(api.requests.filter((r) => r.method === 'GET')).toHaveLength(2)
  })

  it('adding a reward never goes past the largest cost (review L33)', async () => {
    const set = rewardSet()
    set.rewards = [{ ...set.rewards[0]!, cost: 900_000_000 }]
    const { wrapper } = await mountEditor({}, set)
    await wrapper.get('[data-test="rewards-add"]').trigger('click')
    await wrapper.get('[data-test="rewards-add"]').trigger('click')
    const costs = wrapper
      .findAll<HTMLInputElement>('input[data-test="rewards-cost"]')
      .map((input) => input.element.value)
    expect(costs).toEqual(['900000000', '1000000000', '999999999'])
    expect(wrapper.find('[data-test="rewards-title-error"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Enter whole points')
  })

  it('shows a title renamed on Twitch and what Save sets it to (QA-11)', async () => {
    const set = rewardSet()
    set.rewards[0] = { ...set.rewards[0]!, title: 'Big bid' }
    const { wrapper } = await mountEditor({}, set)
    expect(titles(wrapper)[0]).toBe('Big bid')
    const renamed = wrapper.get('[data-test="rewards-renamed"]')
    expect(renamed.text()).toContain('Renamed on Twitch. Saving sets it back to “Auction 100”.')
    // The counter counts the title Save sets, so it stands with it (review nit), not with
    // "Big bid".
    expect(renamed.get('[data-test="rewards-title-count"]').text()).toBe('11/45')
    expect(wrapper.findAll('[data-test="rewards-title-count"]')).toHaveLength(4)
    // Editing the prefix previews the new title instead.
    await wrapper.get('input[data-test="rewards-prefix"]').setValue('Bid')
    expect(titles(wrapper)[0]).toBe('Bid 100')
    expect(wrapper.find('[data-test="rewards-renamed"]').exists()).toBe(false)
  })

  it('shows deleted-on-Twitch and retiring rewards', async () => {
    const set = rewardSet()
    set.rewards[1] = { ...set.rewards[1]!, state: 'missing', errorCode: 'deleted_on_twitch' }
    set.rewards.push({
      cost: 25_000,
      color: '#FF0000',
      title: 'Auction 25000',
      state: 'retiring',
      enabled: false,
      paused: true,
    })
    const { wrapper } = await mountEditor({}, set)
    expect(titles(wrapper)).toHaveLength(4)
    expect(wrapper.get('[data-test="rewards-row-error"]').text()).toBe(
      'Deleted on Twitch. Save to create it again.',
    )
    expect(wrapper.get('[data-test="rewards-retiring"]').text()).toContain('Auction 25000')
  })
})
