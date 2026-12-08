// Thin, typed access to the Telegram Mini App API (telegram-web-app.js).
// Everything degrades gracefully when a method is missing (old clients,
// or the page opened in a normal browser).

interface BiometricManager {
  isInited: boolean
  isBiometricAvailable: boolean
  biometricType: 'finger' | 'face' | 'unknown'
  isAccessRequested: boolean
  isAccessGranted: boolean
  isBiometricTokenSaved: boolean
  init(cb?: () => void): void
  requestAccess(params: { reason?: string }, cb?: (granted: boolean) => void): void
  authenticate(params: { reason?: string }, cb?: (ok: boolean, token?: string) => void): void
  updateBiometricToken(token: string, cb?: (ok: boolean) => void): void
  openSettings(): void
}

interface BackButton {
  show(): void
  hide(): void
  onClick(cb: () => void): void
  offClick(cb: () => void): void
}

interface PopupButton { id?: string; type?: 'default' | 'ok' | 'close' | 'cancel' | 'destructive'; text?: string }

export interface TgWebApp {
  initData: string
  initDataUnsafe: { user?: { id: number; first_name?: string; language_code?: string } }
  version: string
  platform: string
  colorScheme: 'light' | 'dark'
  isExpanded: boolean
  isFullscreen?: boolean
  ready(): void
  expand(): void
  close(): void
  isVersionAtLeast(v: string): boolean
  setHeaderColor?(c: string): void
  setBackgroundColor?(c: string): void
  setBottomBarColor?(c: string): void
  enableClosingConfirmation?(): void
  disableClosingConfirmation?(): void
  disableVerticalSwipes?(): void
  enableVerticalSwipes?(): void
  requestFullscreen?(): void
  exitFullscreen?(): void
  showConfirm?(msg: string, cb: (ok: boolean) => void): void
  showAlert?(msg: string, cb?: () => void): void
  showPopup?(p: { title?: string; message: string; buttons?: PopupButton[] }, cb?: (id: string) => void): void
  downloadFile?(p: { url: string; file_name: string }, cb?: (ok: boolean) => void): void
  openLink?(url: string): void
  onEvent?(ev: string, cb: (...a: unknown[]) => void): void
  offEvent?(ev: string, cb: (...a: unknown[]) => void): void
  HapticFeedback?: {
    impactOccurred(style: 'light' | 'medium' | 'heavy' | 'rigid' | 'soft'): void
    notificationOccurred(type: 'error' | 'success' | 'warning'): void
    selectionChanged(): void
  }
  BackButton?: BackButton
  BiometricManager?: BiometricManager
}

declare global {
  interface Window { Telegram?: { WebApp?: TgWebApp } }
}

export const tg: TgWebApp | undefined = window.Telegram?.WebApp

export function initData(): string {
  return tg?.initData ?? ''
}

export function atLeast(v: string): boolean {
  try {
    return !!tg && tg.isVersionAtLeast(v)
  } catch {
    return false
  }
}

export const haptic = {
  tap() { try { if (atLeast('6.1')) tg?.HapticFeedback?.impactOccurred('light') } catch { /* ignore */ } },
  ok() { try { if (atLeast('6.1')) tg?.HapticFeedback?.notificationOccurred('success') } catch { /* ignore */ } },
  err() { try { if (atLeast('6.1')) tg?.HapticFeedback?.notificationOccurred('error') } catch { /* ignore */ } },
  warn() { try { if (atLeast('6.1')) tg?.HapticFeedback?.notificationOccurred('warning') } catch { /* ignore */ } },
}

/** Native confirm dialog, falling back to window.confirm. */
export function confirmDialog(message: string): Promise<boolean> {
  return new Promise(resolve => {
    if (tg?.showConfirm && atLeast('6.2')) {
      try {
        tg.showConfirm(message, ok => resolve(ok))
        return
      } catch { /* fall through */ }
    }
    resolve(window.confirm(message))
  })
}

/** Native popup with custom buttons; resolves with the pressed id ('' if dismissed). */
export function popup(title: string, message: string, buttons: PopupButton[]): Promise<string> {
  return new Promise(resolve => {
    if (tg?.showPopup && atLeast('6.2')) {
      try {
        tg.showPopup({ title, message, buttons }, id => resolve(id || ''))
        return
      } catch { /* fall through */ }
    }
    const destructive = buttons.find(b => b.type === 'destructive' || b.type === 'default' || b.type === 'ok')
    resolve(window.confirm(`${title}\n\n${message}`) ? destructive?.id ?? 'ok' : '')
  })
}

let backHandler: (() => void) | null = null
export function setBack(handler: (() => void) | null) {
  const bb = tg?.BackButton
  if (!bb || !atLeast('6.1')) return
  if (backHandler) bb.offClick(backHandler)
  backHandler = handler
  if (handler) {
    bb.onClick(handler)
    bb.show()
  } else {
    bb.hide()
  }
}

export function biometric(): BiometricManager | undefined {
  return atLeast('7.2') ? tg?.BiometricManager : undefined
}

export function initBiometric(): Promise<BiometricManager | undefined> {
  const bm = biometric()
  if (!bm) return Promise.resolve(undefined)
  if (bm.isInited) return Promise.resolve(bm)
  return new Promise(resolve => {
    let done = false
    const t = setTimeout(() => { if (!done) { done = true; resolve(undefined) } }, 3000)
    try {
      bm.init(() => { if (!done) { done = true; clearTimeout(t); resolve(bm) } })
    } catch {
      clearTimeout(t)
      resolve(undefined)
    }
  })
}

export function setup() {
  if (!tg) return
  try {
    tg.ready()
    tg.expand()
    if (atLeast('7.7')) tg.disableVerticalSwipes?.()
    if (atLeast('6.2')) tg.enableClosingConfirmation?.()
  } catch { /* ignore */ }
}

export function toggleFullscreen(): boolean {
  if (!tg || !atLeast('8.0')) return false
  try {
    if (tg.isFullscreen) tg.exitFullscreen?.()
    else tg.requestFullscreen?.()
    return true
  } catch {
    return false
  }
}

export function download(url: string, name: string) {
  const abs = new URL(url, location.href).toString()
  if (tg?.downloadFile && atLeast('8.0')) {
    try {
      tg.downloadFile({ url: abs, file_name: name })
      return
    } catch { /* fall back */ }
  }
  const a = document.createElement('a')
  a.href = abs
  a.download = name
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
}
