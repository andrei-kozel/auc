import { useBoardColumns } from '@/features/auction/useBoardLayout'

/**
 * Whether the moderator view has two columns: from the same width as the streamer's board (DT-18).
 * A moderator often has the stream in the other half of the screen.
 */
export const useWideLayout = useBoardColumns
