import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h, nextTick, ref, type Ref } from 'vue'
import AModal from '../../components/AModal/AModal.vue'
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

  it('focus in a dialog opened from an item still counts as focus on that item (review)', async () => {
    const items = ref(['a', 'b', 'c'])
    const open = ref(false)
    const List = defineComponent(() => {
      const root = ref<HTMLElement>()
      useFocusRecovery(root, 'li', items)
      return () =>
        h('div', [
          h(
            'ul',
            { ref: root },
            items.value.map((id) =>
              h('li', { key: id }, [h('button', { id, onClick: () => (open.value = true) }, id)]),
            ),
          ),
          h(
            AModal,
            { open: open.value, 'onUpdate:open': (v: boolean) => (open.value = v), title: 'Bids' },
            () => h('button', { id: 'inside' }, 'Remove'),
          ),
        ])
    })
    const wrapper = mount(List, { attachTo: document.body })
    button('b').focus()
    button('b').click()
    await flushPromises()
    expect(document.activeElement).toBe(button('inside'))
    expect(document.querySelector('[role="dialog"]')?.getAttribute('data-owner')).toBe('b')
    // The item goes away and its dialog closes with it.
    items.value = ['a', 'c']
    open.value = false
    await nextTick()
    await flushPromises()
    expect(document.activeElement).toBe(button('c'))
    wrapper.unmount()
  })
})
