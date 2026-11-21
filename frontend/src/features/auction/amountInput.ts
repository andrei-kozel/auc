import { MaxBidAmount } from '@/shared/api/contract'
import { parseAmount } from '@/shared/lib/amount'

type Translate = (key: string, named?: Record<string, unknown>) => string

export interface AmountCheck {
  value?: number
  error?: string
}

/** Validates an amount field (whole points, min..MaxBidAmount); empty → `empty` if given. */
export function checkAmount(
  text: string,
  t: Translate,
  options: { min?: number; empty?: number; num?: (value: number) => string } = {},
): AmountCheck {
  if (text.trim() === '' && options.empty !== undefined) return { value: options.empty }
  const value = parseAmount(text)
  if (value === undefined) return { error: t('lots.amountInvalid') }
  const min = options.min ?? 1
  if (value < min)
    return { error: min >= 1 ? t('lots.amountPositive') : t('lots.amountNotNegative') }
  if (value > MaxBidAmount)
    return { error: t('lots.amountTooLarge', { max: (options.num ?? String)(MaxBidAmount) }) }
  return { value }
}

/** MIME type of a queued bid being dragged onto a lot. */
export const BidDragType = 'application/x-auc-bid'
