/**
 * The layouts of the board, by window width (UX-05): one column with tabs below 900 px, two columns
 * from there. From 1100 px the lots are the table; between the two the table has no room for the
 * names, so the lots are cards there as on a phone.
 */
import { useMediaQuery } from '@/shared/lib/useMediaQuery'

export const boardColumns = 900
export const boardTable = 1100

export const useBoardColumns = () => useMediaQuery(`(min-width: ${boardColumns}px)`)
export const useBoardTable = () => useMediaQuery(`(min-width: ${boardTable}px)`)

/**
 * A mouse and room next to a button: small forms open beside it. Otherwise they are sheets, where
 * the field stays above the on-screen keyboard.
 */
export const useInlineForms = () =>
  useMediaQuery(`(min-width: ${boardColumns}px) and (pointer: fine)`)
