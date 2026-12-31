import { MaxLotNameLength, type Bid, type CommandPayloads } from '@/shared/api/contract'
import { askedTitle } from './asked'

/**
 * The name offered for a new lot from a queued bid: the title AI found or read in it, else the message, else
 * the nickname. Cut by characters (code points), as the server counts them: never half an emoji.
 */
export function newLotName(bid: Bid): string {
  const text = (askedTitle(bid)?.title || bid.message || bid.nickname).trim()
  return [...text].slice(0, MaxLotNameLength).join('').trim()
}

/**
 * `queue.createLot` for that name. Named as the title AI found, the lot also gets the title's
 * type, links and console; under any other name it is the person's own lot.
 */
export function createLotPayload(bid: Bid, name: string): CommandPayloads['queue.createLot'] {
  const item = bid.check?.item
  return item && name === newLotName(bid)
    ? { bidId: bid.id, name, itemId: item.id }
    : { bidId: bid.id, name }
}
