import {
  BuiltinAuctionTypes,
  type BuiltinAuctionType,
  type CustomAuctionType,
} from '@/shared/api/contract'
import type { LotType } from '@/shared/ui'

type Translate = (key: string) => string

export function isBuiltinType(type: string | undefined): type is BuiltinAuctionType {
  return (BuiltinAuctionTypes as readonly string[]).includes(type ?? '')
}

export const customPrefix = 'custom:'

/**
 * The display name of an auction or lot type: i18n for built-ins, the stored label for custom.
 * A type nobody can name is "Other", like its chip colour: an id means nothing to a reader.
 */
export function auctionTypeLabel(
  type: string | undefined,
  typeLabel: string | undefined,
  t: Translate,
) {
  if (isBuiltinType(type)) return t(`auctionTypes.${type}`)
  return typeLabel || (type ? t('auctionTypes.other') : '')
}

/**
 * A lot's type label. Lots inherit the auction type (M1): a custom lot type takes the
 * auction's stored label (QA BUG-06). A lot from before the auction changed its type keeps the
 * old one, which only the streamer's own settings can name (`customTypes`); pass them only
 * where the auction is the signed-in user's, as ids repeat between streamers.
 */
export function lotTypeLabel(
  lotType: string | undefined,
  auction: { type: string; typeLabel: string } | undefined,
  t: Translate,
  customTypes: readonly CustomAuctionType[] = [],
) {
  const label =
    auction && lotType === auction.type
      ? auction.typeLabel
      : customTypes.find((custom) => lotType === `${customPrefix}${custom.id}`)?.name
  return auctionTypeLabel(lotType, label, t)
}

/** The lot-type colour key for AChip (custom types use "other"). */
export function chipType(type: string | undefined): LotType {
  return isBuiltinType(type) ? type : 'other'
}
