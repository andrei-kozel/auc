import type { RouteLocationRaw } from 'vue-router'

/** Another streamer's board, opened from the moderator view (M4-08): what its header needs. */
export interface ModeratedBoard {
  streamer: string
  /** "you are Co-host" */
  role: string
  /** The board and the streamer's dashboard; left out without the right to see amounts. */
  dashboard?: RouteLocationRaw
  /** This viewer has no other place to log out: a moderator without a channel of their own. */
  logout?: boolean
}
