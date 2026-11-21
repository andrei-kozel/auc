type Translate = (key: string) => string

const known = ['manual', 'twitch', 'donationalerts', 'donatepay']

/** Display name of a bid source (unknown sources show their id). */
export function sourceLabel(source: string, t: Translate): string {
  return known.includes(source) ? t(`sources.${source}`) : source
}
