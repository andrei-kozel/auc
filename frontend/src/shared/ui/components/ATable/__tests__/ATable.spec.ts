import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import ATable from '../ATable.vue'

afterEach(() => vi.restoreAllMocks())

describe('ATable', () => {
  it('fades the edge where more columns are out of sight (UX-14)', async () => {
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(256)
    vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockReturnValue(640)
    const wrapper = mount(ATable, { props: { caption: 'Lots', minWidth: '640px' } })
    const box = wrapper.get<HTMLElement>('.a-table-scroll')
    const edges = () => ['before', 'after'].filter((s) => box.classes(`a-table-scroll--${s}`))
    await nextTick()
    expect(edges()).toEqual(['after'])
    box.element.scrollLeft = 100
    await box.trigger('scroll')
    expect(edges()).toEqual(['before', 'after'])
    box.element.scrollLeft = 384
    await box.trigger('scroll')
    expect(edges()).toEqual(['before'])
  })

  it('has no soft edge when everything fits', async () => {
    const wrapper = mount(ATable, { props: { caption: 'Lots' } })
    await nextTick()
    expect(wrapper.classes().join(' ')).not.toMatch(/before|after/)
  })
})
