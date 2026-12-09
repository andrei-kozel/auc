#!/usr/bin/env node
/**
 * Public bundle budget (m5-design §9.2, §10.1, PD5-23): what a first visit to a public page
 * (/@handle…) downloads — the app entry, the `public` chunk, every chunk they import statically,
 * their CSS, and the messages of one language (main.ts loads the active one before mounting; the
 * larger one is counted) — must stay at or under 150 KB gzip. Fonts and other lazily loaded
 * chunks are not counted. Run after `npm run build`; reads dist/.vite/manifest.json.
 *
 *   node scripts/check-public-budget.mjs [distDir] [--budget=<bytes>]
 */
import { existsSync, readFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { gzipSync } from 'node:zlib'

const args = process.argv.slice(2)
const dist = resolve(args.find((a) => !a.startsWith('--')) ?? 'dist')
const budgetArg = args.find((a) => a.startsWith('--budget='))
/** 150 KB, counted in thousands of bytes (the stricter reading). */
const budget = budgetArg ? Number(budgetArg.slice('--budget='.length)) : 150_000

const manifestPath = join(dist, '.vite', 'manifest.json')
if (!existsSync(manifestPath)) {
  console.error(`No manifest at ${manifestPath}. Run "npm run build" first (build.manifest is on).`)
  process.exit(2)
}

/** @type {Record<string, {file: string, name?: string, src?: string, isEntry?: boolean, imports?: string[], css?: string[]}>} */
const manifest = JSON.parse(readFileSync(manifestPath, 'utf8'))

const entryKey = Object.keys(manifest).find((key) => manifest[key].isEntry && key === 'index.html')
const publicKeys = Object.keys(manifest).filter(
  (key) => manifest[key].name === 'public' && !manifest[key].isEntry,
)
if (!entryKey) {
  console.error('The manifest has no index.html entry.')
  process.exit(2)
}
if (publicKeys.length === 0) {
  console.error(
    'The manifest has no "public" chunk: check build.rolldownOptions in vite.config.ts.',
  )
  process.exit(2)
}

/** Chunks reachable through static imports from the given keys. */
function closure(keys) {
  const seen = new Set()
  const stack = [...keys]
  while (stack.length) {
    const key = stack.pop()
    if (seen.has(key) || !manifest[key]) continue
    seen.add(key)
    stack.push(...(manifest[key].imports ?? []))
  }
  return seen
}

/** One language's messages per visit (shared/i18n/index.ts): count the larger one. */
const localeKeys = Object.keys(manifest).filter((key) =>
  /src\/shared\/i18n\/messages\/[a-z]+\.ts$/.test(manifest[key].src ?? key),
)
if (localeKeys.length === 0) {
  console.error('The manifest has no locale message chunks (src/shared/i18n/messages/*.ts).')
  process.exit(2)
}
const gzipOf = (file) => gzipSync(readFileSync(join(dist, file))).length
const localeKey = localeKeys.reduce((a, b) =>
  gzipOf(manifest[a].file) >= gzipOf(manifest[b].file) ? a : b,
)

const chunks = closure([entryKey, ...publicKeys, localeKey])
const files = new Map()
for (const key of chunks) {
  const chunk = manifest[key]
  const role =
    key === entryKey
      ? 'entry'
      : publicKeys.includes(key)
        ? 'public'
        : key === localeKey
          ? 'locale'
          : 'shared'
  files.set(chunk.file, role)
  for (const css of chunk.css ?? []) if (!files.has(css)) files.set(css, `${role} css`)
}

let total = 0
const rows = []
for (const [file, role] of files) {
  const bytes = readFileSync(join(dist, file))
  const gzip = gzipSync(bytes).length
  total += gzip
  rows.push({ file, role, raw: bytes.length, gzip })
}
rows.sort((a, b) => b.gzip - a.gzip)

const kb = (n) => `${(n / 1000).toFixed(1)} KB`
const width = Math.max(...rows.map((r) => r.file.length))
console.log('Public page first load (gzip):')
for (const row of rows)
  console.log(
    `  ${row.file.padEnd(width)}  ${row.role.padEnd(10)}  ${kb(row.raw).padStart(9)} raw  ${kb(row.gzip).padStart(8)} gzip`,
  )
console.log(
  `  ${'total'.padEnd(width)}  ${''.padEnd(10)}  ${''.padStart(13)}  ${kb(total).padStart(8)} gzip`,
)
console.log(`Budget ${kb(budget)}: ${total <= budget ? 'OK' : 'OVER'} (${kb(budget - total)} left)`)
process.exit(total <= budget ? 0 : 1)
