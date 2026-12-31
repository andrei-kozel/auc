/**
 * How the wheel is played next: format, lots per duel and how many lots to spin for. Chosen in
 * the spin settings, from the wheel page in every size or in Settings → Wheel (DT-02).
 */
import type { WheelFormat, WheelSettings } from '@/shared/api/contract'

export interface WheelOptions {
  format: WheelFormat
  group: number
  show: number
}

export const wheelOptionsOf = (wheel: WheelSettings): WheelOptions => ({
  format: wheel.format || 'normal',
  group: wheel.group || 2,
  show: wheel.show || 10,
})
