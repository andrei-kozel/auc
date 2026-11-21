/** requestAnimationFrame, or a 16 ms timer where there is none (tests, very old browsers). */
export function requestFrame(callback: () => void): number {
  if (typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function')
    return window.requestAnimationFrame(callback)
  return setTimeout(callback, 16) as unknown as number
}

export function cancelFrame(handle: number): void {
  if (typeof window !== 'undefined' && typeof window.cancelAnimationFrame === 'function')
    window.cancelAnimationFrame(handle)
  else clearTimeout(handle)
}
