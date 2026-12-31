/**
 * What a queued bid asks for: the title AI found or read in the message, the lots it may belong
 * to, and where to open it. Pure. Every bid that names something gets a link: the title's own,
 * else those of the lot it matches, else a search.
 */
import type { Bid, Link } from '@/shared/api/contract'

export interface AskedTitle {
  title: string
  type: string
  year?: number
  exclusive?: string
  /** False: AI's own words, not in our catalogue. */
  confirmed: boolean
}

export function askedTitle(bid: Bid): AskedTitle | undefined {
  const check = bid.check
  if (!check || check.state === 'checking') return undefined
  if (check.item) return { ...check.item, confirmed: true }
  return check.guess ? { ...check.guess, confirmed: false } : undefined
}

/** A message on one line, as the server's auto-add reads it (`intakeName`). */
export function messageLine(bid: Bid): string {
  return (bid.message ?? '').replace(/\s+/g, ' ').trim()
}

/** The names a lot for this bid could have, the viewer's own words first. */
export function lotNames(bid: Bid): string[] {
  return [messageLine(bid), askedTitle(bid)?.title ?? ''].filter(Boolean)
}

const searches: Record<string, { kind: string; url: string }> = {
  games: { kind: 'steam', url: 'https://store.steampowered.com/search/?term=' },
  movies: { kind: 'imdb', url: 'https://www.imdb.com/find/?q=' },
  series: { kind: 'imdb', url: 'https://www.imdb.com/find/?q=' },
  anime: { kind: 'mal', url: 'https://myanimelist.net/anime.php?q=' },
}

/** A search for text where titles of that type are found; none for other types. */
export function searchLink(type: string | undefined, text: string): Link | undefined {
  const search = searches[type ?? '']
  const term = [...text].slice(0, 100).join('').trim()
  return search && term
    ? { kind: search.kind, url: search.url + encodeURIComponent(term) }
    : undefined
}

export interface AskedLinks {
  links: Link[]
  /** The links are a search, not the title's page. */
  search: boolean
}

export function askedLinks(
  bid: Bid,
  lotLinks: readonly Link[] | undefined,
  auctionType: string | undefined,
): AskedLinks {
  const own = bid.check?.item?.links ?? []
  if (own.length > 0) return { links: own, search: false }
  if (lotLinks?.length) return { links: [...lotLinks], search: false }
  const asked = askedTitle(bid)
  const link = searchLink(asked?.type ?? auctionType, asked?.title ?? messageLine(bid))
  return { links: link ? [link] : [], search: true }
}
