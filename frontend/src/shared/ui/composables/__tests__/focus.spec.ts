import { afterEach, describe, expect, it } from 'vitest'
import { trapTab } from '../focus'

afterEach(() => {
  document.body.innerHTML = ''
})

describe('trapTab', () => {
  it('brings focus that escaped the root back to the nearest end (L35)', () => {
    document.body.innerHTML = `<button id="out">out</button>
      <div id="root"><button id="a">a</button><button id="b">b</button></div>`
    const root = document.getElementById('root')!
    document.getElementById('out')!.focus()
    const forward = new KeyboardEvent('keydown', { key: 'Tab', cancelable: true })
    trapTab(forward, root)
    expect(forward.defaultPrevented).toBe(true)
    expect(document.activeElement?.id).toBe('a')

    document.getElementById('out')!.focus()
    const back = new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, cancelable: true })
    trapTab(back, root)
    expect(document.activeElement?.id).toBe('b')
  })

  it('wraps from the last item to the first', () => {
    document.body.innerHTML = `<div id="root"><button id="a">a</button><button id="b">b</button></div>`
    const root = document.getElementById('root')!
    document.getElementById('b')!.focus()
    const event = new KeyboardEvent('keydown', { key: 'Tab', cancelable: true })
    trapTab(event, root)
    expect(document.activeElement?.id).toBe('a')
  })
})
