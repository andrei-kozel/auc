import type { CustomAuctionType } from '@/shared/api/contract'

/**
 * A stable id for a new custom type (`[a-z0-9-]{1,40}`, unique): a slug of the name, or
 * `type-N` for names without Latin letters or digits (e.g. Cyrillic).
 */
export function customTypeId(name: string, existing: readonly CustomAuctionType[]): string {
  const taken = new Set(existing.map((type) => type.id))
  const slug = name
    .normalize('NFKD')
    .replace(/[\u0300-\u036f]/g, '')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 34)
    .replace(/-+$/, '')
  const base = slug || 'type'
  if (slug && !taken.has(base)) return base
  for (let n = 2; ; n++) {
    const id = `${base}-${n}`
    if (!taken.has(id)) return id
  }
}
