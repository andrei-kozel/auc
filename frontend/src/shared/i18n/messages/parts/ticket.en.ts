/** The public ticket page of verifiable random (M7-03), `/tickets/:id`. */
const ticket = {
  title: 'Ticket {n}',
  pageTitle: 'Wheel ticket {n}',
  lead: 'Check a spin of the auction wheel yourself.',
  loading: 'Loading the ticket…',
  notFound: 'There is no such ticket. A ticket is deleted together with its auction.',
  notFoundTitle: 'Ticket not found',
  refresh: 'Refresh',
  auctionLink: 'Open the auction',
  created: 'Made {date}',
  states: {
    waiting: 'Not used yet',
    playing: 'Being played',
    done: 'Finished',
    cancelled: 'Given up',
    unused: 'Never used',
  },
  about: {
    waiting:
      'The number behind this fingerprint is still secret. It decides the next spin. Come back after it.',
    playing: 'The wheel is still turning or the game is still on. The number is shown at the end.',
    cancelled: 'The game was given up, so there is no winner to check.',
    unused: 'The auction ended before this number was used.',
  },
  verdict: {
    checking: 'Checking the result in your browser…',
    match: 'The result matches',
    matchBody: 'Your browser repeated every draw from the number below and got the same result.',
    differs: 'The result does not match',
    differsSeed: 'The number below does not belong to the fingerprint shown before the spin.',
    differsResult: 'Your browser repeated every draw from the number below and got another result.',
    seedOnly: 'The number matches its fingerprint',
    notChecked:
      'The result could not be checked: this ticket does not say which lots were drawn and who won.',
    failed: 'This browser can’t run the check. Try a current browser and a secure (https) address.',
  },
  meaningTitle: 'What this proves',
  meaning:
    'The fingerprint was shown before the spin, and it fits only this one number. So the streamer and the moderators could not know the result or choose it. It does not protect against the operator of this service: the service itself holds the number until the spin is over.',
  fingerprint: 'Fingerprint, shown before the spin (SHA-256)',
  seed: 'Number, shown after the spin',
  seedSecret: 'Still secret',
  format: 'Format',
  formats: {
    normal: 'Normal: one spin',
    dropout: 'Dropout',
    dropoutClassic: 'Dropout, classic',
    battle: 'Battle Royale, lots per duel: {n}',
  },
  show: 'Lots to spin for',
  winner: 'Winner',
  lotsTitle: 'Lots at the start',
  lot: 'Lot {n}',
  points: '{amount} pts',
  chance: '{chance}% chance',
  outTitle: 'Order of leaving',
  outHint: 'First to last. The one that stayed won.',
  allTitle: 'All tickets of this auction',
  allHint: 'Every spin has its own ticket, so repeated spins can be seen here.',
  thisOne: 'this ticket',
}

export default ticket
export type TicketMessages = typeof ticket
