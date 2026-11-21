// Mirrors backend/internal/auction/model.go. Keep the two in sync
// (or generate this file from an OpenAPI schema once the API exists).

export type BidSource = 'manual' | 'twitch' | 'donationalerts' | 'donatepay'

export interface Bid {
  id: string
  nickname: string
  title: string
  amount: number
  originalAmount?: number
  currency?: string
  source: BidSource
  externalId?: string
  createdAt: string
  placedBy: string
}

export interface LotLink {
  kind: string
  url: string
}

export interface Lot {
  id: string
  number: number
  name: string
  type: string
  links: LotLink[]
  bids: Bid[]
}

export const lotTotal = (lot: Lot): number => lot.bids.reduce((sum, bid) => sum + bid.amount, 0)
