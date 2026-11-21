import { BuiltinAuctionTypes, type BuiltinAuctionType } from '@/shared/api/contract'
import type { LotType } from '@/shared/ui'

type Translate = (key: string) => string

export function isBuiltinType(type: string | undefined): type is BuiltinAuctionType {
  return (BuiltinAuctionTypes as readonly string[]).includes(type ?? '')
}

export const customPrefix = 'custom:'

/** The display name of an auction or lot type: i18n for built-ins, the stored label for custom. */
export function auctionTypeLabel(
  type: string | undefined,
  typeLabel: string | undefined,
  t: Translate,
) {
  if (isBuiltinType(type)) return t(`auctionTypes.${type}`)
  if (typeLabel) return typeLabel
  return (type ?? '').startsWith(customPrefix)
    ? (type ?? '').slice(customPrefix.length)
    : (type ?? '')
}

/** The lot-type colour key for AChip (custom types use "other"). */
export function chipType(type: string | undefined): LotType {
  return isBuiltinType(type) ? type : 'other'
}
