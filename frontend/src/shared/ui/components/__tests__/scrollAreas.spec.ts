import { readFileSync, readdirSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

/**
 * A scroll area has to be positioned. Screen-reader-only text is `position: absolute`: in an
 * area that is not, it does not scroll with the rest and makes the page behind as tall as the
 * whole list (QA: a 2,700 px board with AI results in the queue). jsdom has no layout, so this
 * reads the rules; e2e/desktop.spec.ts measures the board.
 */
const root = resolve(__dirname, '../../../..')
const files = readdirSync(root, { recursive: true, encoding: 'utf8' }).filter((file) =>
  /\.(vue|css)$/.test(file),
)

describe('scroll areas', () => {
  it('are all positioned', () => {
    let areas = 0
    const unpositioned: string[] = []
    for (const file of files) {
      const text = readFileSync(resolve(root, file), 'utf8')
      const css = file.endsWith('.css') ? text : (text.split(/<style[^>]*>/)[1] ?? '')
      const positioned = new Set<string>()
      const scrolling: string[] = []
      for (const [, selector = '', body = ''] of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
        const name = selector.replace(/\/\*[\s\S]*?\*\//g, '').trim()
        if (/(^|\s)position:/.test(body)) positioned.add(name)
        if (/overflow(-[xy])?: (auto|scroll)/.test(body)) scrolling.push(name)
      }
      areas += scrolling.length
      for (const name of scrolling)
        // A modifier (`--fill`) is on the same element as its block.
        if (!positioned.has(name) && !positioned.has(name.replace(/--[\w-]+$/, '')))
          unpositioned.push(`${file}: ${name}`)
    }
    expect(areas).toBeGreaterThan(10)
    expect(unpositioned).toEqual([])
  })
})
