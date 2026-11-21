/**
 * English UI messages (the source of truth for keys; ru.ts must match).
 * vue-i18n message syntax: `{name}` interpolates; `@`, `$`, `|`, `{` and `}` are special —
 * write a literal one as {'@'}.
 */
const en = {
  app: {
    name: 'auc',
  },
  common: {
    retry: 'Try again',
    logout: 'Log out',
    logoutAll: 'Log out everywhere',
  },
  locale: {
    label: 'Language',
  },
  toast: {
    dismiss: 'Dismiss',
    region: 'Notifications',
  },
  errors: {
    network: 'Can’t reach the server. Check your connection and try again.',
    rateLimited: 'Too many requests. Try again in {seconds} s.',
    rateLimitedSoon: 'Too many requests. Wait a moment and try again.',
    unavailable: 'The service is briefly unavailable. Try again in a moment.',
    unknown: 'Something went wrong. Try again.',
  },
  login: {
    aboutLabel: 'About {app}',
    tagline: 'Let chat decide.',
    pitch:
      'Live auctions funded by channel points and donations. Highest bid wins, or spin the wheel.',
    title: 'Log in to {app}',
    lead: 'Log in with the Twitch account you stream from.',
    button: 'Log in with Twitch',
    privacy:
      'We only receive your Twitch user ID and display name. {app} never stores your email address.',
    unreachable: 'Can’t reach {app} right now, so we don’t know if you’re logged in.',
    errors: {
      login_failed: 'Logging in didn’t work. Try again.',
      login_cancelled: 'The Twitch login was cancelled. Nothing was changed.',
      login_expired: 'The login took too long and expired. Try again.',
      login_unavailable: 'Logging in with Twitch isn’t available on this server right now.',
    },
  },
  onboarding: {
    eyebrow: 'One last step',
    title: 'Pick your handle',
    lead: 'Your handle is your public address on {app}. Viewers find your auction history there.',
    label: 'Handle',
    hint: '3–25 characters: lowercase letters, numbers and _.',
    previewLabel: 'Your public page',
    checking: 'Checking…',
    available: 'This handle is available.',
    checkFailed: 'Couldn’t check this handle right now. You can still continue.',
    reasons: {
      handle_invalid: 'Use 3–25 characters: a–z, 0–9 and _.',
      handle_reserved: 'This handle is reserved. Pick another one.',
      handle_taken: 'This handle is already taken.',
      tooShort: 'Use at least 3 characters.',
      tooLong: 'Use at most 25 characters.',
      invalidChars: 'Only a–z, 0–9 and _ are allowed.',
    },
    submit: 'Continue',
    signedInAs: 'Signed in as {name}.',
    notYou: 'Not you? Log out',
  },
  home: {
    greeting: 'Hi, {name}',
    handleLabel: 'Your handle',
    publicPageLabel: 'Public page',
    boardTitle: 'The auction board is on its way',
    boardSoon: 'It arrives with milestone M1. There’s nothing else to do here yet.',
    sessionsTitle: 'Sessions',
    logoutAllHint: 'Ends your sessions on every device, including this one.',
    logoutFailed: 'Couldn’t log out. Try again.',
  },
  connection: {
    live: 'Live',
    connecting: 'Connecting…',
    reconnecting: 'Reconnecting…',
    offline: 'Offline',
    reconnectingBanner:
      'Live updates paused: the connection to {app} was lost. The board catches up by itself when it’s back.',
    retryNow: 'Retry now',
    unauthorizedBanner: 'Your session ended. Log in again to keep running the auction.',
    login: 'Log in',
    forbiddenBanner: 'You no longer have access to this auction.',
  },
}

export type MessageSchema = typeof en

export default en
