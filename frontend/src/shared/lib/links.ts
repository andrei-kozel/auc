/** Links that come from data (a lot, a catalogue title): shown only when they are web links. */

/** The host of a link for "Open on …" labels; the URL itself when it does not parse. */
export function linkHost(url: string): string {
  try {
    return new URL(url).host.replace(/^www\./, '')
  } catch {
    return url
  }
}

/** Only http(s) links are rendered as links (a lot link is streamer-typed data). */
export function safeHref(url: string): string | undefined {
  try {
    const parsed = new URL(url)
    return parsed.protocol === 'https:' || parsed.protocol === 'http:' ? parsed.href : undefined
  } catch {
    return undefined
  }
}
