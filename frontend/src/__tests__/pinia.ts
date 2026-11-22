import { getActivePinia, type Pinia } from 'pinia'

/**
 * Disposes every store of the active Pinia. Stores that listen to the module-level realtime
 * emitters (settings, integrations, redemptions) would otherwise keep reacting in later tests.
 */
export function disposeStores(): void {
  const pinia = getActivePinia() as (Pinia & { _s: Map<string, { $dispose(): void }> }) | undefined
  pinia?._s.forEach((store) => store.$dispose())
}
