import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, it } from 'vitest'

// jsdom applies no media queries; e2e/boardPhone.spec.ts measures the fields in a browser.
it('text in fields is 16 px on touch screens, or an iPhone zooms in on them', () => {
  const css = readFileSync(resolve(__dirname, '../field.css'), 'utf8')
  expect(css).toMatch(
    /@media \(pointer: coarse\) \{\s*\.a-field__native \{\s*font-size: var\(--font-size-xl\);/,
  )
  const tokens = readFileSync(resolve(__dirname, '../../tokens/tokens.css'), 'utf8')
  expect(tokens).toMatch(/--font-size-xl: 16px;/)
})
