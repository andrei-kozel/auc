import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createAppI18n } from '@/shared/i18n'
import type { WheelSettings } from '@/shared/api/contract'
import { defaultSettings } from '../store'
import WheelSection from '../components/WheelSection.vue'
import { validCentreUrl } from '@/features/wheel/centreUrl'
import { lastOf } from '@/__tests__/fetchMock'

function mountSection(value: WheelSettings = defaultSettings().wheel) {
  const wrapper = mount(WheelSection, {
    props: {
      modelValue: value,
      'onUpdate:modelValue': (next: WheelSettings) => wrapper.setProps({ modelValue: next }),
    },
    global: { plugins: [createAppI18n('en')] },
  })
  return wrapper
}

const current = (wrapper: ReturnType<typeof mountSection>) =>
  wrapper.props('modelValue') as WheelSettings
const lastValid = (wrapper: ReturnType<typeof mountSection>) =>
  lastOf(wrapper.emitted<[boolean]>('valid') ?? [])?.[0]

afterEach(() => {
  vi.useRealTimers()
})

describe('validCentreUrl', () => {
  it.each([
    ['https://cdn.example.com/a.png', true],
    ['http://cdn.example.com/a.png', false],
    ['javascript:alert(1)', false],
    ['https://user:pw@example.com/a.png', false],
    ['https://example.com/a b.png', false],
    ['https://example.com/\u0007.png', false],
    [`https://example.com/${'a'.repeat(2048)}`, false],
    ['', false],
    // M3 review M18: what Go's CheckImageURL refuses but the browser's URL parser takes.
    ['HTTPS://cdn.example.com/a.png', true],
    ['https://@example.com/a.png', false],
    ['https:example.com/a.png', false],
    ['https:/example.com/a.png', false],
    ['https://example.com/\u200ba.png', false],
    ['https://example.com/\u202ea.png', false],
    ['https://example.com\\evil.com/a.png', false],
    ['https://%41.com/a.png', false],
    ['https://example.com/%zz.png', false],
    ['https://example.com/a.png#%zz', false],
    ['https://example.com/a.png?x=%zz', true],
    ['https://example.com/a\\b.png', true],
    [`https://example.com/${'é'.repeat(1015)}`, false], // 2,050 bytes, 1,035 characters
    [`https://example.com/${'é'.repeat(1014)}`, true], // 2,048 bytes
  ])('%s → %s', (url, ok) => {
    expect(validCentreUrl(url)).toBe(ok)
  })
})

describe('WheelSection', () => {
  it('edits a fixed duration in seconds and dividing', async () => {
    const wrapper = mountSection()
    await wrapper.find('[data-test="wheel-fixed"] [role="spinbutton"]').trigger('keydown', {
      key: 'ArrowUp',
    })
    expect(current(wrapper).duration.fixedMs).toBe(13_000)
    await wrapper.find('[data-test="wheel-dividing"] [role="spinbutton"]').trigger('keydown', {
      key: 'End',
    })
    expect(current(wrapper).dividing).toBe(8)
  })

  it('refuses a random range whose longest is below its shortest', async () => {
    const wrapper = mountSection({
      ...defaultSettings().wheel,
      duration: { mode: 'random', fixedMs: 12_000, minMs: 9_000, maxMs: 8_000 },
    })
    await flushPromises()
    expect(lastValid(wrapper)).toBe(false)
    expect(wrapper.text()).toContain('can’t be shorter')
  })

  it('leaving Random with an inverted range fixes it, as the server checks it in either mode (M3 review M18)', async () => {
    const wrapper = mountSection({
      ...defaultSettings().wheel,
      duration: { mode: 'random', fixedMs: 12_000, minMs: 9_000, maxMs: 8_000 },
    })
    await flushPromises()
    expect(lastValid(wrapper)).toBe(false)
    const modes = wrapper.findAll('[data-test="wheel-duration-mode"] [role="radio"]')
    await modes[0]?.trigger('click')
    await flushPromises()
    expect(current(wrapper).duration).toMatchObject({ mode: 'fixed', minMs: 9_000, maxMs: 9_000 })
    expect(lastValid(wrapper)).toBe(true)
    expect(wrapper.find('[data-test="wheel-range-error"]').exists()).toBe(false)
  })

  it('an inverted range in Fixed mode is invalid and says so (M3 review M18)', async () => {
    const wrapper = mountSection({
      ...defaultSettings().wheel,
      duration: { mode: 'fixed', fixedMs: 12_000, minMs: 9_000, maxMs: 8_000 },
    })
    await flushPromises()
    expect(lastValid(wrapper)).toBe(false)
    expect(wrapper.find('[data-test="wheel-range-error"]').exists()).toBe(true)
  })

  it('says an empty image address is what blocks saving (M3 review M18)', async () => {
    const wrapper = mountSection()
    const kinds = wrapper.findAll('[data-test="wheel-centre-kind"] [role="radio"]')
    await kinds[1]?.trigger('click')
    await flushPromises()
    expect(lastValid(wrapper)).toBe(false)
    expect(wrapper.text()).toContain('Enter the https:// address of an image')
  })

  it('picks a built-in image and validates an image address', async () => {
    const wrapper = mountSection()
    await wrapper.find('[data-test="wheel-builtin-crown"]').trigger('change')
    expect(current(wrapper).centerImage).toEqual({ kind: 'builtin', builtin: 'crown' })

    const kinds = wrapper.findAll('[data-test="wheel-centre-kind"] [role="radio"]')
    await kinds[1]?.trigger('click')
    expect(current(wrapper).centerImage.kind).toBe('url')
    await flushPromises()
    expect(lastValid(wrapper)).toBe(false)

    const input = wrapper.find('[data-test="wheel-centre-url"]')
    await input.setValue('http://example.com/a.png')
    expect(wrapper.text()).toContain('Use an https:// address')
    expect(current(wrapper).centerImage.url).toBeUndefined()

    vi.useFakeTimers()
    await input.setValue('https://exam')
    await input.setValue('https://example.com/a.png')
    await flushPromises()
    expect(current(wrapper).centerImage.url).toBe('https://example.com/a.png')
    expect(lastValid(wrapper)).toBe(true)
    // The preview waits for a pause in typing: no request for each prefix.
    expect(wrapper.find('img').exists()).toBe(false)
    vi.advanceTimersByTime(500)
    await flushPromises()
    const img = wrapper.find('img')
    expect(img.attributes('src')).toBe('https://example.com/a.png')
    expect(img.attributes('referrerpolicy')).toBe('no-referrer')
    await img.trigger('error')
    expect(wrapper.find('[data-test="wheel-centre-failed"]').exists()).toBe(true)
  })
})
