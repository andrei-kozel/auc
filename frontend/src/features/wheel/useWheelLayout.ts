/**
 * The layouts of the wheel page (WH-01, WH-02), by window:
 * - `wide`, from 900 px: the lists beside the wheel, the controls above it;
 * - `stack`, below that: one line, the whole wheel and a bar of controls at the bottom;
 * - `side`, a phone on its side: the wheel at full height, everything else to its right.
 * The styles follow the class this gives, so the script and the styles never disagree.
 */
import { computed } from 'vue'
import { useMediaQuery } from '@/shared/lib/useMediaQuery'

export type WheelLayout = 'wide' | 'stack' | 'side'

export const sideQuery =
  '(max-height: 500px) and (min-width: 480px) and (max-width: 1100px) and (orientation: landscape)'
export const stackQuery = '(max-width: 899.98px)'

export function useWheelLayout() {
  const side = useMediaQuery(sideQuery, false)
  const stack = useMediaQuery(stackQuery, false)
  return computed<WheelLayout>(() => (side.value ? 'side' : stack.value ? 'stack' : 'wide'))
}
