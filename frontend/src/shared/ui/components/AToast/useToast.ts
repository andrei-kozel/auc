import { reactive, readonly } from 'vue'

export type ToastTone = 'neutral' | 'danger' | 'success'

export interface ToastOptions {
  message: string
  tone?: ToastTone
  /** Action button text, e.g. "Undo". */
  actionLabel?: string
  onAction?: () => void
  /** ms before auto-dismiss; 0 keeps it until dismissed. Default 6000, 10000 with an action. */
  duration?: number
}

export interface Toast extends Required<Pick<ToastOptions, 'message' | 'tone' | 'duration'>> {
  id: number
  actionLabel?: string
  onAction?: () => void
}

const MAX_VISIBLE = 3
const state = reactive<{ toasts: Toast[] }>({ toasts: [] })
const timers = new Map<number, ReturnType<typeof setTimeout>>()
let nextId = 1

function clearTimer(id: number) {
  const t = timers.get(id)
  if (t) clearTimeout(t)
  timers.delete(id)
}

function dismiss(id: number) {
  clearTimer(id)
  const index = state.toasts.findIndex((t) => t.id === id)
  if (index !== -1) state.toasts.splice(index, 1)
}

function schedule(toast: Toast) {
  clearTimer(toast.id)
  if (toast.duration > 0)
    timers.set(
      toast.id,
      setTimeout(() => dismiss(toast.id), toast.duration),
    )
}

function show(options: ToastOptions): number {
  const toast: Toast = {
    id: nextId++,
    message: options.message,
    tone: options.tone ?? 'neutral',
    duration: options.duration ?? (options.actionLabel ? 10000 : 6000),
    actionLabel: options.actionLabel,
    onAction: options.onAction,
  }
  state.toasts.push(toast)
  while (state.toasts.length > MAX_VISIBLE) {
    const oldest = state.toasts[0]
    if (oldest) dismiss(oldest.id)
  }
  schedule(toast)
  return toast.id
}

/**
 * Changes a visible toast in place (e.g. a countdown). A new `duration` restarts its timer.
 * Returns false when the toast is gone.
 */
function update(
  id: number,
  patch: Partial<Pick<Toast, 'message' | 'tone' | 'duration' | 'actionLabel' | 'onAction'>>,
): boolean {
  const toast = state.toasts.find((t) => t.id === id)
  if (!toast) return false
  Object.assign(toast, patch)
  if (patch.duration !== undefined) schedule(toast)
  return true
}

/** Pause auto-dismiss while the pointer or focus is on a toast. */
function pause(id: number) {
  clearTimer(id)
}

function resume(id: number) {
  const toast = state.toasts.find((t) => t.id === id)
  if (toast) schedule(toast)
}

function clearAll() {
  for (const id of timers.keys()) clearTimer(id)
  state.toasts.splice(0)
}

/** App-wide toast queue. Render <AToastRegion /> once (App.vue). */
export function useToast() {
  return { toasts: readonly(state).toasts, show, update, dismiss, pause, resume, clearAll }
}
