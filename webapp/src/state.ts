import { useEffect, useReducer } from 'preact/hooks'
import { t } from './i18n'

export interface Store<T> {
  get(): T
  set(v: T): void
  update(fn: (v: T) => T): void
  sub(fn: () => void): () => void
}

export function store<T>(initial: T): Store<T> {
  let value = initial
  const subs = new Set<() => void>()
  return {
    get: () => value,
    set(v) {
      value = v
      subs.forEach(f => f())
    },
    update(fn) {
      this.set(fn(value))
    },
    sub(fn) {
      subs.add(fn)
      return () => { subs.delete(fn) }
    },
  }
}

export function useStore<T>(s: Store<T>): T {
  const [, force] = useReducer((x: number, _: void) => x + 1, 0)
  useEffect(() => s.sub(() => force()), [s])
  return s.get()
}

export interface Me {
  user?: { id: number; first_name?: string; username?: string; language_code?: string }
  token?: string
  hostname: string
  version: string
  language: string
  pin_set: boolean
  biometric_set: boolean
  second_factor: boolean
  /** No PIN or Face ID yet: the panel must create a PIN first. */
  setup_required?: boolean
  /** The PIN / Face ID was given in this session. */
  unlocked?: boolean
  elevated: boolean
  elevated_until?: string
  elevation_minutes: number
}

export const meStore = store<Me | null>(null)

export interface Toast { id: number; text: string; kind: 'ok' | 'err' | 'info' }
export const toasts = store<Toast[]>([])
let toastId = 0

export function toast(text: string, kind: Toast['kind'] = 'info') {
  if (!text) return // a cancelled confirmation is not an error
  const id = ++toastId
  toasts.update(list => [...list.slice(-2), { id, text, kind }])
  setTimeout(() => toasts.update(list => list.filter(t => t.id !== id)), kind === 'err' ? 5000 : 2600)
}

/** Whether the computer answers. */
export const netStore = store(true)

export async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    toast(t('clip.copied'), 'ok')
  } catch {
    toast(t('term.copy_failed'), 'err')
  }
}

/** Polls fn every ms while the page is visible; returns a stop function. */
export function poll(fn: () => void, ms: number): () => void {
  let timer: number | undefined
  let stopped = false
  const tick = () => {
    if (stopped) return
    if (document.visibilityState === 'visible') fn()
    timer = window.setTimeout(tick, ms)
  }
  tick()
  return () => {
    stopped = true
    if (timer) clearTimeout(timer)
  }
}
