/**
 * Initials as drawn in the design: two words → first letter of each ("Carlic Bot" → "CB");
 * one word, or a trailing one-letter word → first two letters ("kira_m" → "KI").
 * Spaces, _ - and . separate words.
 */
export function initials(name: string): string {
  const words = name
    .trim()
    .split(/[\s_.-]+/)
    .filter(Boolean)
  const [first, second] = words
  if (!first) return '?'
  const letters =
    second && [...second].length > 1 ? [[...first][0], [...second][0]] : [...first].slice(0, 2)
  return letters.join('').toUpperCase()
}
