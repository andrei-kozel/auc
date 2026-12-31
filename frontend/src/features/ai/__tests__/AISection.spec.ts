import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { json, lastOf, mockApi, type Handler } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import { useToast } from '@/shared/ui'
import type { AIRules, AISettings, AIStatus, Me } from '@/shared/api/generated/dto'
import SettingsView from '@/features/settings/SettingsView.vue'
import AISection from '../components/AISection.vue'
import { aiRules, aiSettings, aiStatus } from '../__fixtures__/ai'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

afterEach(() => {
  vi.unstubAllGlobals()
  useToast().clearAll()
  document.body.innerHTML = ''
})

const empty =
  (kind: string): Handler =>
  () =>
    json(200, aiRules({ kind, version: 0, rules: [], hash: '' }))

async function open(
  options: { status?: Partial<AIStatus>; routes?: Record<string, Handler>; attach?: boolean } = {},
) {
  const api = mockApi({
    'GET /api/v1/ai/settings': () => json(200, aiSettings()),
    'GET /api/v1/ai/rules/games': () => json(200, aiRules()),
    'GET /api/v1/ai/rules/movies': empty('movies'),
    'GET /api/v1/ai/rules/series': empty('series'),
    'GET /api/v1/ai/rules/anime': empty('anime'),
    ...options.routes,
  })
  const { wrapper } = await mountView(AISection, '/settings', {
    me,
    props: { status: aiStatus(options.status) },
    attach: options.attach,
  })
  await flushPromises()
  const find = (name: string) => wrapper.find(`[data-test="${name}"]`)
  const press = async (name: string, key: string) => {
    await find(name).get('[role="spinbutton"]').trigger('keydown', { key })
  }
  const puts = () => api.requests.filter((r) => r.method === 'PUT')
  return { wrapper, api, find, press, puts }
}

describe('Settings → AI checks (M6-05)', () => {
  it.each([
    ['is not available', () => json(200, aiStatus({ available: false }))],
    ['cannot be read', () => json(500, { code: 'internal', message: 'x' })],
  ])('shows nothing about AI when the status %s', async (_name, status) => {
    mockApi({ 'GET /api/v1/ai/status': status })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    expect(wrapper.find('#ai').exists()).toBe(false)
    expect(wrapper.find('a[href="#ai"]').exists()).toBe(false)
  })

  it('has its own section and link when AI is available', async () => {
    mockApi({ 'GET /api/v1/ai/status': () => json(200, aiStatus({ inPlan: false })) })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    expect(wrapper.find('#ai').exists()).toBe(true)
    expect(wrapper.get('a[href="#ai"]').text()).toBe('AI checks')
  })

  it('explains the feature and asks for Pro without the plan, and loads nothing', async () => {
    const { find, api, wrapper } = await open({ status: { inPlan: false } })
    expect(find('ai-needs-pro').text()).toContain('Pro plan')
    expect(wrapper.text()).toContain('With rules you also get a score')
    expect(find('ai-settings').exists()).toBe(false)
    expect(api.requests).toHaveLength(0)
  })

  it('says what is sent to the AI provider, and what is used', async () => {
    const { find } = await open()
    expect(find('ai-privacy').text()).toBe(
      'Only the text of the message goes to the AI provider, never the viewer’s name.',
    )
    expect(find('ai-usage').text()).toContain('120 of 1,000 checks used')
    expect(find('ai-usage').text()).toContain('Starts again from 0 on Jan 1, 2027.')
  })

  it('shows a trial’s allowance as a total', async () => {
    const { find } = await open({ status: { resetsAt: undefined, total: 100 } })
    expect(find('ai-usage').text()).toContain('This is the total for your trial.')
  })

  it('saves the settings with the version read', async () => {
    const { find, press, puts } = await open({
      routes: {
        'PUT /api/v1/ai/settings': (r) => json(200, { ...(r.body as AISettings), version: 4 }),
      },
    })
    expect(find('draft-save').exists()).toBe(false)
    await find('ai-on').get('[role="switch"]').trigger('click')
    await press('ai-add-from', 'ArrowUp')
    await inputOf(find('ai-min-amount')).setValue('1 500')
    await find('draft-save').trigger('click')
    await flushPromises()
    expect(puts()[0]?.body).toEqual(aiSettings({ on: true, addFrom: 8, minAmount: 1500 }))
    expect(lastOf(useToast().toasts)?.message).toBe('AI settings saved.')
    expect(find('draft-save').exists()).toBe(false)
  })

  it('keeps 1 ≤ reject < add ≤ 10 and says what each score does', async () => {
    const { find, press } = await open()
    expect(
      find('ai-outcomes')
        .findAll('li')
        .map((li) => li.text()),
    ).toEqual([
      'Score 7–10: the bid joins its lot, or gets a new one.',
      'Score 4–6: the bid waits for you.',
      'Score 1–3: the bid waits, marked “Rejected by AI”.',
    ])
    await press('ai-add-from', 'Home')
    await press('ai-add-from', 'ArrowDown')
    const value = (name: string) =>
      find(name).get('[role="spinbutton"]').attributes('aria-valuenow')
    expect(value('ai-add-from')).toBe('4')
    await press('ai-reject-up-to', 'End')
    expect(value('ai-reject-up-to')).toBe('3')
    expect(find('ai-outcomes').findAll('li')).toHaveLength(2)
    await press('ai-reject-up-to', 'Home')
    await press('ai-reject-up-to', 'ArrowDown')
    expect(value('ai-reject-up-to')).toBe('1')
    await press('ai-add-from', 'End')
    await press('ai-add-from', 'ArrowUp')
    expect(value('ai-add-from')).toBe('10')
  })

  it('does not send an amount it cannot read', async () => {
    const { find, puts, wrapper } = await open()
    await inputOf(find('ai-min-amount')).setValue('lots')
    await find('draft-save').trigger('click')
    await flushPromises()
    expect(puts()).toHaveLength(0)
    expect(wrapper.find('[aria-invalid="true"]').exists()).toBe(true)
  })

  it('offers automatic refunds only when the operator allows them, with a warning', async () => {
    const without = await open()
    expect(without.find('ai-auto-refund').exists()).toBe(false)
    const { find } = await open({ status: { autoRefund: true } })
    expect(find('ai-auto-refund-warning').exists()).toBe(false)
    await find('ai-auto-refund').get('[role="switch"]').trigger('click')
    expect(find('ai-auto-refund-warning').text()).toContain('AI can be wrong.')
  })

  it('keeps the edits when a save fails', async () => {
    const { find } = await open({
      routes: { 'PUT /api/v1/ai/settings': () => json(500, { code: 'internal', message: 'x' }) },
    })
    await inputOf(find('ai-min-amount')).setValue('250')
    await find('draft-save').trigger('click')
    await flushPromises()
    expect(inputOf(find('ai-min-amount')).element.value).toBe('250')
    expect(find('draft-save').exists()).toBe(true)
    expect(lastOf(useToast().toasts)?.tone).toBe('danger')
  })

  it('on a conflict loads the newer settings and lets the streamer keep their own edit', async () => {
    let stored = aiSettings()
    const { find, press, puts } = await open({
      routes: {
        'GET /api/v1/ai/settings': () => json(200, stored),
        'PUT /api/v1/ai/settings': (r) => {
          const body = r.body as AISettings
          if (body.version !== stored.version)
            return json(409, { code: 'conflict', message: 'x', seq: stored.version })
          stored = { ...body, version: body.version + 1 }
          return json(200, stored)
        },
      },
    })
    stored = aiSettings({ version: 9, minAmount: 700 })
    await press('ai-add-from', 'ArrowUp')
    await find('draft-save').trigger('click')
    await flushPromises()
    expect(find('draft-remote').exists()).toBe(true)
    expect(lastOf(useToast().toasts)?.message).toContain('Your edits are kept')

    await find('draft-mine').trigger('click')
    await find('draft-save').trigger('click')
    await flushPromises()
    // The other tab's amount survives: this draft never touched it.
    expect(lastOf(puts())?.body).toEqual(aiSettings({ version: 9, addFrom: 8, minAmount: 700 }))
  })

  it('or takes the newer settings', async () => {
    let version = 3
    const { find, press } = await open({
      routes: {
        'GET /api/v1/ai/settings': () => json(200, aiSettings({ version, addFrom: version })),
        'PUT /api/v1/ai/settings': () => json(409, { code: 'conflict', message: 'x' }),
      },
    })
    version = 6
    await press('ai-add-from', 'ArrowUp')
    await find('draft-save').trigger('click')
    await flushPromises()
    await find('draft-theirs').trigger('click')
    expect(find('ai-add-from').get('[role="spinbutton"]').attributes('aria-valuenow')).toBe('6')
    expect(find('draft-save').exists()).toBe(false)
  })
})

describe('AI rule editor (M6-05)', () => {
  const saveRules: Record<string, Handler> = {
    'PUT /api/v1/ai/rules/games': (r) =>
      json(200, { ...aiRules(), ...(r.body as AIRules), version: 3, hash: 'hash-2' }),
  }

  it('loads a type when its tab is opened', async () => {
    const { wrapper, find, api } = await open()
    const asked = () => api.requests.filter((r) => r.url.includes('/rules/')).map((r) => r.url)
    expect(asked()).toEqual(['/api/v1/ai/rules/games'])
    expect(wrapper.findAll('[data-test="ai-rule"]')).toHaveLength(2)
    const tabs = find('ai-tabs').findAll('[role="tab"]')
    expect(tabs.map((b) => b.text())).toEqual(['Games', 'Movies', 'Series', 'Anime'])
    await tabs[3]?.trigger('click')
    await flushPromises()
    expect(asked()).toEqual(['/api/v1/ai/rules/games', '/api/v1/ai/rules/anime'])
    expect(find('ai-rules-anime').text()).toContain('No rules here yet.')
  })

  it('adds, changes and removes rules and saves them with the version', async () => {
    const { wrapper, find, puts } = await open({ routes: saveRules, attach: true })
    await wrapper.findAll('[data-test="ai-rule-remove"]')[0]?.trigger('click')
    await find('ai-rule-add').trigger('click')
    await flushPromises()
    const areas = wrapper.findAll<HTMLTextAreaElement>('textarea')
    expect(document.activeElement).toBe(areas[1]?.element)
    await areas[1]?.setValue('  Has a\nRussian voice-over ')
    const kinds = wrapper.findAll('[data-test="ai-rule-kind"]')
    await kinds[1]?.findAll('[role="radio"]')[1]?.trigger('click')
    // A must-have rule has no importance.
    expect(wrapper.findAll('[data-test="ai-rule-weight"]')).toHaveLength(1)
    await wrapper
      .get('[data-test="ai-rule-weight"] [role="spinbutton"]')
      .trigger('keydown', { key: 'ArrowUp' })
    await find('ai-rules-games').get('[data-test="draft-save"]').trigger('click')
    await flushPromises()
    expect(puts()[0]?.body).toEqual({
      version: 2,
      rules: [
        { id: 'r2', text: 'Shorter than 20 h', hard: false, weight: 8 },
        {
          id: expect.stringMatching(/^[A-Za-z0-9_-]{1,40}$/),
          text: 'Has a Russian voice-over',
          hard: true,
          weight: 0,
        },
      ],
    })
    expect(lastOf(useToast().toasts)?.message).toBe('Rules saved.')
  })

  it('points at an empty rule instead of sending it', async () => {
    const { find, puts } = await open({ routes: saveRules })
    await find('ai-rule-add').trigger('click')
    await find('ai-rules-games').get('[data-test="draft-save"]').trigger('click')
    await flushPromises()
    expect(puts()).toHaveLength(0)
    expect(find('ai-rules-games').text()).toContain('Write the rule or remove it.')
  })

  it('stops at 20 rules and says so', async () => {
    const rules = Array.from({ length: 20 }, (_, i) => ({
      id: `r${i}`,
      text: `Rule ${i}`,
      hard: false,
      weight: 5,
    }))
    const { find, wrapper } = await open({
      routes: { 'GET /api/v1/ai/rules/games': () => json(200, aiRules({ rules })) },
    })
    await find('ai-rule-add').trigger('click')
    expect(wrapper.findAll('[data-test="ai-rule"]')).toHaveLength(20)
    expect(find('ai-rules-games').text()).toContain('You can have 20 rules for each type.')
  })

  it('keeps what was typed through a tab change, a failure and a conflict', async () => {
    let answer = () => json(500, { code: 'internal', message: 'x' })
    const { wrapper, find } = await open({
      routes: { 'PUT /api/v1/ai/rules/games': () => answer() },
    })
    const text = () => wrapper.findAll<HTMLTextAreaElement>('textarea')[0]
    await text()?.setValue('On Steam or GOG')
    const tabs = find('ai-tabs').findAll('[role="tab"]')
    await tabs[1]?.trigger('click')
    await flushPromises()
    expect(find('ai-unsaved').text()).toBe('Not saved yet: Games.')
    await tabs[0]?.trigger('click')

    const save = () => find('ai-rules-games').get('[data-test="draft-save"]').trigger('click')
    await save()
    await flushPromises()
    expect(text()?.element.value).toBe('On Steam or GOG')

    answer = () => json(409, { code: 'conflict', message: 'x', seq: 5 })
    await save()
    await flushPromises()
    expect(text()?.element.value).toBe('On Steam or GOG')
    expect(find('draft-remote').exists()).toBe(true)
    await find('draft-theirs').trigger('click')
    expect(text()?.element.value).toBe('Available on Steam')
  })
})

/** The `<input>` of an AInput found by its data-test (attributes go to the input itself). */
function inputOf(field: { element: Element; setValue: (value: string) => Promise<void> }) {
  return field as { element: HTMLInputElement; setValue: (value: string) => Promise<void> }
}
