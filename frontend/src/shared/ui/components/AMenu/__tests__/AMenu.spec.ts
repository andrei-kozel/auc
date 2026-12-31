import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import AMenu from '../AMenu.vue'

const items = [
  { id: 'split', label: 'Split', icon: 'split' as const, test: 'split' },
  { id: 'random', label: 'Random lot', disabled: true },
  { id: 'delete', label: 'Delete', danger: true, test: 'delete' },
]

async function open(softDisabled = false) {
  const wrapper = mount(AMenu, {
    attachTo: document.body,
    props: { items, label: 'More actions', softDisabled },
    attrs: { 'data-test': 'more', class: 'mine' },
  })
  await wrapper.get('[data-test="more"]').trigger('click')
  await flushPromises()
  return wrapper
}

const panel = () => document.querySelector<HTMLElement>('[role="dialog"]')
const focused = () => document.activeElement?.textContent?.trim()

function press(key: string) {
  document.activeElement?.dispatchEvent(
    new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }),
  )
}

afterEach(() => {
  document.body.innerHTML = ''
})

describe('AMenu', () => {
  it('names the button and the menu, and passes attributes to the button', async () => {
    const wrapper = await open()
    const button = wrapper.get('button')
    expect(button.attributes('aria-label')).toBe('More actions')
    expect(button.attributes('aria-expanded')).toBe('true')
    expect(button.classes()).not.toContain('mine')
    expect(wrapper.classes()).toEqual(expect.arrayContaining(['a-menu', 'mine']))
    expect(panel()?.getAttribute('aria-label')).toBe('More actions')
  })

  it('moves with the arrow keys, Home and End, past disabled actions', async () => {
    await open()
    expect(focused()).toBe('Split')
    press('ArrowDown')
    expect(focused()).toBe('Delete')
    press('ArrowDown')
    expect(focused()).toBe('Split')
    press('ArrowUp')
    expect(focused()).toBe('Delete')
    press('Home')
    expect(focused()).toBe('Split')
    press('End')
    expect(focused()).toBe('Delete')
  })

  it('selects with the menu closed and focus back on the button', async () => {
    const wrapper = await open()
    document.querySelector<HTMLElement>('[data-test="delete"]')!.click()
    await flushPromises()
    expect(wrapper.emitted('select')).toEqual([['delete']])
    expect(panel()).toBeNull()
    expect(document.activeElement).toBe(wrapper.get('button').element)
  })

  it('stays closed while its button waits', async () => {
    await open(true)
    expect(panel()).toBeNull()
  })
})
