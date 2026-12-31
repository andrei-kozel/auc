import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { setRealtimeClient } from '@/shared/api/ws'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'
import { json } from '@/__tests__/fetchMock'
import DashboardView from '../DashboardView.vue'
import { mockByPath, mountDashboard, split } from './dashboardHarness'
import { dashboardSummary } from '../__fixtures__/dashboard'

beforeEach(() => {
  setRealtimeClient(createFakeRealtime())
  vi.stubGlobal('matchMedia', () => ({
    matches: false,
    addEventListener() {},
    removeEventListener() {},
  }))
})
afterEach(() => {
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
})

describe('the dashboard below 900 px (PG-12)', () => {
  it('has the numbers before the explanation and the search, and the type as a list', async () => {
    const { requests } = mockByPath({
      'GET /api/v1/dashboard/summary': () => json(200, dashboardSummary()),
    })
    const { wrapper } = await mountDashboard(DashboardView, '/dashboard')
    await flushPromises()
    const html = wrapper.html()
    const numbers = html.indexOf('data-test="dashboard-kpis"')
    expect(numbers).toBeGreaterThan(0)
    expect(html.indexOf('How your auctions went')).toBeGreaterThan(numbers)
    expect(html.indexOf('data-test="viewer-search"')).toBeGreaterThan(numbers)
    expect(wrapper.find('[data-test="dashboard-type-all"]').exists()).toBe(false)

    await wrapper.get('select[data-test="dashboard-type"]').setValue('movies')
    await flushPromises()
    const last = requests.filter((r) => split(r.url).path.endsWith('/summary')).slice(-1)[0]
    expect(split(last!.url).query.type).toBe('movies')
  })
})
