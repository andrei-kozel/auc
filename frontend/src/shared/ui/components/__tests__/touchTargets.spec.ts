import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

/**
 * Touch targets ≥ 44 px on touch screens (m4-design §8, M4-08 QA): small controls grow under
 * `(pointer: coarse)` and keep their compact size for a mouse. jsdom applies no media queries,
 * so these check the rules themselves; the sizes were measured in Chromium with touch emulation.
 */
const source = (file: string) => readFileSync(resolve(__dirname, '..', file), 'utf8')

/** The rules inside the first `@media (pointer: coarse)` block in a file. */
function coarseBlock(file: string): string {
  const text = source(file)
  const start = text.indexOf('@media (pointer: coarse) {')
  expect(start, `${file} has a coarse-pointer block`).toBeGreaterThan(-1)
  const open = text.indexOf('{', start)
  let depth = 0
  for (let i = open; i < text.length; i++) {
    if (text[i] === '{') depth++
    if (text[i] === '}' && --depth === 0) return text.slice(open + 1, i)
  }
  throw new Error(`unclosed block in ${file}`)
}

describe('touch targets', () => {
  it('has a 44 px token', () => {
    expect(source('../tokens/tokens.css')).toMatch(/--touch-target-min: 44px;/)
  })

  it.each([
    ['AButton/AButton.vue', '.a-button--sm', ['height', 'min-width']],
    ['AIconButton/AIconButton.vue', '.a-icon-button--sm', ['width', 'height']],
    ['AIconButton/AIconButton.vue', '.a-icon-button--md', ['width', 'height']],
    ['field.css', '.a-field--sm .a-field__control', ['min-height']],
    ['ASegmented/ASegmented.vue', '.a-segmented--sm .a-segmented__item', ['height']],
    [
      'ASegmented/ASegmented.vue',
      '.a-segmented:not(.a-segmented--stack) .a-segmented__item',
      ['flex-basis'],
    ],
    ['ACheckbox/ACheckbox.vue', '.a-checkbox', ['min-width', 'min-height']],
    ['AChip/AChip.vue', '.a-chip--interactive', ['height']],
    ['AChip/AChip.vue', '.a-chip__remove', ['width']],
    ['AToast/AToast.vue', '.a-toast__dismiss', ['width', 'height']],
    ['AToast/AToast.vue', '.a-toast__action', ['height']],
  ])('%s: %s grows to the token', (file, selector, properties) => {
    const block = coarseBlock(file)
    const rules = [...block.matchAll(/([^{}]+)\{([^}]*)\}/g)].filter((m) =>
      m[1]!.split(',').some((s) => s.trim() === selector),
    )
    expect(rules.length, `${selector} in the coarse block`).toBeGreaterThan(0)
    const declarations = rules.map((m) => m[2]).join(';')
    for (const property of properties) {
      expect(declarations).toMatch(new RegExp(`(^|[\\s;])${property}: var\\(--touch-target-min\\)`))
    }
  })
})
