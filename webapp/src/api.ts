import { initData } from './telegram'
import { t } from './i18n'
import { meStore, netStore, type Me } from './state'

/** Directory the app is served from (ends with "/"), e.g. /<secret>/ */
export const base = location.pathname.replace(/[^/]*$/, '')

let token = ''

export class ApiError extends Error {
  status: number
  code: string
  constructor(status: number, code: string, message: string) {
    super(message)
    this.status = status
    this.code = code
  }
}

export function sessionToken() {
  return token
}

let authing: Promise<Me> | null = null
// Telegram's initData never changes while the page is open: once it is too
// old, asking again (every poll would) cannot succeed.
let expired: ApiError | null = null

/** Exchanges Telegram's signed initData for a session token. */
export function authenticate(): Promise<Me> {
  if (authing) return authing
  if (expired) return Promise.reject(expired)
  authing = (async () => {
    try {
      const data = initData()
      if (!data) throw new ApiError(0, 'no_init_data', 'Open this page from the Telegram bot.')
      const res = await fetch(base + 'api/auth', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ init_data: data }),
      })
      const body = await res.json().catch(() => ({}))
      if (!res.ok) {
        const err = new ApiError(res.status, body.error || 'auth', body.message || res.statusText)
        if (err.code === 'expired') expired = err
        throw err
      }
      token = body.token
      meStore.set(body as Me)
      return body as Me
    } finally {
      authing = null
    }
  })()
  return authing
}

const pause = (ms: number) => new Promise(r => setTimeout(r, ms))

/** fetch that notices when the computer cannot be reached (and when it can again). */
async function reach(url: string, init: RequestInit): Promise<Response> {
  // Reading twice does no harm, so one lost packet is not worth an error.
  for (let again = init.method === 'GET'; ; again = false) {
    try {
      const res = await fetch(url, init)
      // 502 and above come from Cloudflare when the tunnel's other end is gone.
      const down = res.status >= 502 && !res.headers.get('Content-Type')?.includes('json')
      if (down && again) {
        await pause(700)
        continue
      }
      if (netStore.get() === down) setDown(down)
      return res
    } catch (e) {
      if ((e as Error).name === 'AbortError') throw e
      if (again) {
        await pause(700)
        continue
      }
      if (netStore.get()) setDown(true)
      throw e
    }
  }
}

let probing = false
function setDown(down: boolean) {
  netStore.set(!down)
  if (!down || probing) return
  probing = true
  void (async () => {
    while (!netStore.get()) {
      await pause(3000)
      if (document.visibilityState !== 'visible') continue
      try {
        if ((await fetch(base + 'healthz', { cache: 'no-store' })).ok) netStore.set(true)
      } catch { /* still away */ }
    }
    probing = false
  })()
}

type Elevator = () => Promise<boolean>
let elevator: Elevator | null = null
let asking: Promise<boolean> | null = null
/** The elevation sheet registers itself here. */
export function setElevator(fn: Elevator | null) {
  elevator = fn
}

/** Asks for Face ID / fingerprint / PIN. Resolves true when elevated. */
export async function elevate(): Promise<boolean> {
  const me = meStore.get()
  if (me?.elevated && me.elevated_until && new Date(me.elevated_until).getTime() > Date.now() + 5000) return true
  if (!elevator) return false
  // Several pages can ask at once (they all reconnect when the phone wakes
  // up): one question answers them all.
  asking ??= elevator().finally(() => { asking = null })
  return asking
}

/** Resolves once the lock screen has unlocked the session. */
function waitUnlocked(): Promise<void> {
  return new Promise(resolve => {
    let off = () => {}
    const check = () => {
      if (meStore.get()?.unlocked) {
        off()
        resolve()
      }
    }
    off = meStore.sub(check)
    check()
  })
}

interface Opts {
  body?: unknown
  form?: FormData
  raw?: boolean
  signal?: AbortSignal
  retried?: boolean
  waited?: boolean
  confirmed?: boolean
}

export async function request<T = unknown>(method: string, path: string, opts: Opts = {}): Promise<T> {
  if (!token) await authenticate()
  const headers: Record<string, string> = { Authorization: `Bearer ${token}` }
  let body: BodyInit | undefined
  if (opts.form) body = opts.form
  else if (opts.body !== undefined) {
    headers['Content-Type'] = 'application/json'
    body = JSON.stringify(opts.body)
  }
  const res = await reach(base + 'api/' + path, { method, headers, body, signal: opts.signal })
  if (res.ok) {
    if (opts.raw) return res as unknown as T
    const text = await res.text()
    return (text ? JSON.parse(text) : null) as T
  }
  const err = await res.json().catch(() => ({ error: 'http', message: res.statusText }))
  if (res.status === 401 && !opts.retried) {
    token = ''
    await authenticate()
    return request<T>(method, path, { ...opts, retried: true })
  }
  // The session is locked (a new one after a restart, or no PIN yet): the
  // lock screen takes over, and the request carries on once unlocked.
  if (res.status === 403 && (err.error === 'locked' || err.error === 'setup_required') && !opts.waited) {
    const me = meStore.get()
    if (me) {
      meStore.set({
        ...me, unlocked: false, elevated: false, elevated_until: undefined,
        ...(err.error === 'setup_required' ? { setup_required: true, second_factor: false, pin_set: false, biometric_set: false } : {}),
      })
    }
    await waitUnlocked()
    return request<T>(method, path, { ...opts, waited: true })
  }
  if (res.status === 403 && err.error === 'elevation_required' && !opts.confirmed) {
    const me = meStore.get()
    if (me) meStore.set({ ...me, elevated: false, elevated_until: undefined })
    if (await elevate()) return request<T>(method, path, { ...opts, confirmed: true })
    throw new ApiError(403, 'elevation_cancelled', '')
  }
  throw new ApiError(res.status, err.error || 'http', err.message || res.statusText)
}

export const get = <T>(path: string, signal?: AbortSignal) => request<T>('GET', path, { signal })
export const post = <T>(path: string, body?: unknown) => request<T>('POST', path, { body: body ?? {} })
export const put = <T>(path: string, body?: unknown) => request<T>('PUT', path, { body })
export const del = <T>(path: string, body?: unknown) => request<T>('DELETE', path, body === undefined ? {} : { body })

export async function blob(path: string, method = 'GET'): Promise<Blob> {
  const res = await request<Response>(method, path, { raw: true, ...(method === 'POST' ? { body: {} } : {}) })
  return res.blob()
}

// Cloudflare refuses larger request bodies on its free tunnels.
const TUNNEL_UPLOAD_MAX = 100 * 1000 * 1000

/** Uploads a file (to dir, or the upload folder) and returns its path. */
export async function uploadFile(f: File, dir = ''): Promise<string> {
  if (location.hostname.endsWith('.trycloudflare.com') && f.size > TUNNEL_UPLOAD_MAX - 10000) throw new Error(t('files.tunnel_limit'))
  const form = new FormData()
  form.append('file', f, f.name)
  const r = await request<{ saved: string[] }>('POST', 'files/upload' + (dir ? `?dir=${encodeURIComponent(dir)}` : ''), { form })
  return r.saved[0]
}

export function wsURL(path: string): string {
  const u = new URL(base + 'api/' + path, location.href)
  u.protocol = u.protocol === 'https:' ? 'wss:' : 'ws:'
  return u.toString()
}

/**
 * Brings the session up to date before a WebSocket opens. A socket cannot
 * sign in again, unlock or ask for elevation by itself: a refused handshake
 * is only a bare close. A plain API call first renews an expired token
 * (401), waits for the lock screen, and the server's view of elevation
 * replaces what the page remembers (it is lost when the daemon restarts).
 */
export async function syncSession(): Promise<void> {
  await get('status')
  const m = await get<Me>('me')
  const cur = meStore.get()
  meStore.set({ ...cur, ...m, token: cur?.token, user: cur?.user } as Me)
}

/** Opens an authenticated WebSocket (token carried as a subprotocol). */
export async function openSocket(path: string): Promise<WebSocket> {
  if (!token) await authenticate()
  const ws = new WebSocket(wsURL(path), ['omaremote', token])
  ws.binaryType = 'arraybuffer'
  return ws
}

export function errorText(e: unknown): string {
  if (e instanceof ApiError) {
    switch (e.code) {
      case 'expired':
      case 'not_admin':
      case 'invalid':
        return t('auth.' + e.code)
      case 'no_init_data':
        return t('auth.open_in_tg')
      case 'http':
        return t('err.server', String(e.status))
    }
    return e.message || e.code
  }
  // fetch() itself failed: Chrome "Failed to fetch", Safari "Load failed",
  // Firefox "NetworkError when attempting to fetch resource."
  if (e instanceof TypeError && /fetch|network|load failed/i.test(e.message)) return t('err.network')
  if (e instanceof Error) return e.message
  return String(e)
}
