import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h, ref, type Ref } from 'vue'
import { useFocusRecovery } from '../useFocusRecovery'

afterEach(() => {
  document.body.innerHTML = ''
})

/** A list of buttons; `items` drives what is rendered, `listed` what still exists. */
function mountList(items: Ref<string[]>, listed?: Ref<string[]>) {
  const List = defineComponent(() => {
    const root = ref<HTMLElement>()
    useFocusRecovery(
      root,
      'li',
      items,
      undefined,
      listed ? (item) => listed.value.includes((item as HTMLElement).dataset.id ?? '') : undefined,
    )
    return () =>
      h('div', [
        h(
          'ul',
          { ref: root },
          items.value.map((id) => h('li', { key: id, 'data-id': id }, [h('button', { id }, id)])),
        ),
        h('button', { id: 'outside' }, 'outside'),
      ])
  })
  return mount(List, { attachTo: document.body })
}

const button = (id: string) => document.getElementById(id) as HTMLButtonElement
const tick = () => new Promise((resolve) => setTimeout(resolve, 0))

describe('useFocusRecovery', () => {
  it('moves focus to the item now in the removed one’s place', async () => {
    const items = ref(['a', 'b', 'c'])
    const wrapper = mountList(items)
    button('b').focus()
    items.value = ['a', 'c']
    await flushPromises()
    expect(document.activeElement).toBe(button('c'))
    wrapper.unmount()
  })

  it('leaves focus alone after the user clicked away to empty space (M27)', async () => {
    const items = ref(['a', 'b', 'c'])
    const wrapper = mountList(items)
    button('b').focus()
    button('b').blur() // focus goes to <body>, the button stays in the page
    await tick()
    items.value = ['a', 'c']
    await flushPromises()
    expect(document.activeElement).toBe(document.body)
    wrapper.unmount()
  })

  it('forgets the item once focus moved outside the list (M27)', async () => {
    const items = ref(['a', 'b', 'c'])
    const wrapper = mountList(items)
    button('b').focus()
    button('outside').focus()
    button('outside').blur()
    items.value = ['a', 'c']
    await flushPromises()
    expect(document.activeElement).toBe(document.body)
    wrapper.unmount()
  })

  it('does not pull focus back to a row that only scrolled out of a windowed list (M27)', async () => {
    const items = ref(['a', 'b', 'c'])
    const listed = ref(['a', 'b', 'c'])
    const wrapper = mountList(items, listed)
    button('b').focus()
    items.value = ['c'] // windowed away; 'b' still exists
    await flushPromises()
    expect(document.activeElement).not.toBe(button('c'))
    wrapper.unmount()
  })
})
