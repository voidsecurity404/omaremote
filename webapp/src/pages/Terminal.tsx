import { Terminal as XTerm } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { useEffect, useRef, useState } from 'preact/hooks'
import { ApiError, del, elevate, errorText, get, openSocket, post, syncSession } from '../api'
import { Button, Empty, Spinner } from '../components/ui'
import { t } from '../i18n'
import { toast } from '../state'
import { confirmDialog, haptic, toggleFullscreen } from '../telegram'
import type { TermInfo } from '../types'

const FONT_KEY = 'omaremote.termFont'

function themeFromTelegram() {
  const css = getComputedStyle(document.documentElement)
  const bg = css.getPropertyValue('--term-bg').trim() || '#0f1115'
  return {
    background: bg,
    foreground: '#e6e6e6',
    cursor: '#f5c542',
    selectionBackground: '#3a4a6b',
    black: '#1d1f21', red: '#ff6b6b', green: '#7bd88f', yellow: '#f5c542',
    blue: '#6cb6ff', magenta: '#d38aea', cyan: '#56d4dd', white: '#d0d0d0',
    brightBlack: '#666a73', brightRed: '#ff8787', brightGreen: '#9be9a8', brightYellow: '#ffe08a',
    brightBlue: '#9ccfff', brightMagenta: '#e6b3f5', brightCyan: '#8ee8ee', brightWhite: '#ffffff',
  }
}

const KEYS: { label: string; seq?: string; mod?: 'ctrl' | 'alt' }[] = [
  { label: 'Esc', seq: '\x1b' },
  { label: 'Tab', seq: '\t' },
  { label: 'Ctrl', mod: 'ctrl' },
  { label: 'Alt', mod: 'alt' },
  { label: '↑', seq: '\x1b[A' },
  { label: '↓', seq: '\x1b[B' },
  { label: '←', seq: '\x1b[D' },
  { label: '→', seq: '\x1b[C' },
  { label: '^C', seq: '\x03' },
  { label: '^D', seq: '\x04' },
  { label: '^Z', seq: '\x1a' },
  { label: '^L', seq: '\x0c' },
  { label: '^R', seq: '\x12' },
  { label: '|', seq: '|' },
  { label: '~', seq: '~' },
  { label: '/', seq: '/' },
  { label: '-', seq: '-' },
  { label: 'Home', seq: '\x1b[H' },
  { label: 'End', seq: '\x1b[F' },
  { label: 'PgUp', seq: '\x1b[5~' },
  { label: 'PgDn', seq: '\x1b[6~' },
]

export function TerminalPage() {
  const [list, setList] = useState<TermInfo[] | null>(null)
  const [active, setActive] = useState<string>('')
  const [error, setError] = useState('')

  const refresh = async (select?: string) => {
    try {
      const l = await get<TermInfo[]>('terminals')
      setList(l)
      setError('')
      const live = l.filter(x => !x.exited)
      if (select) setActive(select)
      else if (!l.find(x => x.id === active)) setActive(live[live.length - 1]?.id ?? l[l.length - 1]?.id ?? '')
    } catch (e) {
      setError(errorText(e))
      setList([])
    }
  }

  useEffect(() => { void refresh() }, [])

  const create = async () => {
    try {
      const info = await post<TermInfo>('terminals', { cols: 80, rows: 24 })
      haptic.ok()
      await refresh(info.id)
    } catch (e) {
      const msg = errorText(e)
      if (msg) toast(msg, 'err')
    }
  }

  const close = async (id: string) => {
    if (!(await confirmDialog(t('term.close_q')))) return
    await del(`terminals/${id}`)
    if (id === active) setActive('')
    await refresh()
  }

  if (list === null) return <Spinner label={t('loading')} />

  return (
    <div class="term-page">
      <div class="term-tabs">
        {list.map((s, i) => (
          <button type="button" class={`term-tab ${s.id === active ? 'active' : ''} ${s.exited ? 'exited' : ''}`} onClick={() => setActive(s.id)}>
            <span>{s.title} {i + 1}</span>
            <span class="term-x" onClick={e => { e.stopPropagation(); void close(s.id) }}>✕</span>
          </button>
        ))}
        <button type="button" class="term-tab add" onClick={create}>＋</button>
      </div>
      {error && <div class="error-box">⚠️ {error}</div>}
      {active ? (
        <TermView key={active} id={active} onExit={() => void refresh()} />
      ) : (
        <Empty icon="🖥">
          <p>{t('term.empty')}</p>
          <Button kind="primary" onClick={create}>{t('term.new')}</Button>
        </Empty>
      )}
    </div>
  )
}

function TermView({ id, onExit }: { id: string; onExit: () => void }) {
  const host = useRef<HTMLDivElement>(null)
  const term = useRef<XTerm | null>(null)
  const ws = useRef<WebSocket | null>(null)
  const [state, setState] = useState<'connecting' | 'open' | 'closed' | 'exited'>('connecting')
  const [mod, setMod] = useState<'' | 'ctrl' | 'alt'>('')
  const modRef = useRef<'' | 'ctrl' | 'alt'>('')
  const [font, setFont] = useState(() => Number(localStorage.getItem(FONT_KEY)) || 13)
  const reconnect = useRef(0)
  const reconnectNow = useRef<() => void>(() => {})
  modRef.current = mod

  const send = (data: string) => {
    const s = ws.current
    if (s && s.readyState === WebSocket.OPEN) s.send(new TextEncoder().encode(data))
  }

  const applyMod = (data: string): string => {
    const m = modRef.current
    if (!m || data.length !== 1) return data
    setMod('')
    if (m === 'ctrl') {
      const c = data.toUpperCase().charCodeAt(0)
      if (c >= 64 && c <= 95) return String.fromCharCode(c - 64)
      if (data === ' ') return '\x00'
      return data
    }
    return '\x1b' + data
  }

  const fit = useRef<FitAddon | null>(null)
  const sendSize = () => {
    const x = term.current
    const s = ws.current
    if (!x || !s || s.readyState !== WebSocket.OPEN) return
    s.send(JSON.stringify({ t: 'resize', cols: x.cols, rows: x.rows }))
  }

  useEffect(() => {
    const x = new XTerm({
      fontFamily: 'ui-monospace, "JetBrainsMono Nerd Font", "Cascadia Code", Menlo, monospace',
      fontSize: font,
      cursorBlink: true,
      scrollback: 5000,
      allowProposedApi: false,
      theme: themeFromTelegram(),
      convertEol: false,
    })
    const f = new FitAddon()
    x.loadAddon(f)
    fit.current = f
    term.current = x
    x.open(host.current!)
    try { f.fit() } catch { /* not visible yet */ }
    x.onData(d => send(applyMod(d)))

    let disposed = false
    let connecting = false
    let timer = 0
    const connect = async () => {
      if (disposed || connecting) return
      if (ws.current && ws.current.readyState <= WebSocket.OPEN) return
      connecting = true
      clearTimeout(timer)
      setState('connecting')
      let s: WebSocket
      try {
        // Renew the token, unlock and refresh elevation first: the socket
        // handshake cannot do any of that, it is just refused.
        await syncSession()
        const list = await get<TermInfo[]>('terminals')
        if (disposed) return
        const me = list.find(x => x.id === id)
        if (!me || me.exited) {
          // Closed elsewhere, or the computer restarted: nothing to attach to.
          setState('exited')
          onExit()
          return
        }
        if (!(await elevate())) {
          setState('closed')
          return
        }
        if (disposed) return
        s = await openSocket(`ws/terminal/${id}`)
      } catch (e) {
        if (!disposed) {
          setState('closed')
          const msg = errorText(e)
          if (msg) toast(msg, 'err')
          if (!(e instanceof ApiError && e.code === 'elevation_cancelled')) retry()
        }
        return
      } finally {
        connecting = false
      }
      ws.current = s
      let gotData = false
      let opened = false
      s.onopen = () => {
        opened = true
        setState('open')
        reconnect.current = 0
        x.reset()
        try { f.fit() } catch { /* ignore */ }
        sendSize()
        x.focus()
      }
      s.onmessage = ev => {
        if (typeof ev.data === 'string') {
          const m = JSON.parse(ev.data)
          if (m.t === 'exit') {
            setState('exited')
            x.write(`\r\n\x1b[90m[${t('term.exited_code', String(m.code))}]\x1b[0m\r\n`)
            onExit()
          }
          return
        }
        gotData = true
        x.write(new Uint8Array(ev.data as ArrayBuffer))
      }
      s.onclose = ev => {
        if (ws.current === s) ws.current = null
        if (disposed) return
        if (ev.code === 1000 || ev.reason === 'shell exited') {
          setState(prev => (prev === 'exited' ? prev : 'closed'))
          return
        }
        setState('closed')
        if (!opened && reconnect.current === 2) toast(t('term.failed'), 'err')
        // Reconnect with backoff (network blips, phone sleep, slow-client drop).
        if (gotData) reconnect.current = Math.min(reconnect.current, 3)
        retry()
      }
    }
    // Reconnect with backoff; after 8 failed tries in a row, wait for the
    // page to become visible again (or a tap on the state) instead.
    const retry = () => {
      if (disposed || reconnect.current >= 8) return
      const delay = Math.min(10000, 500 * 2 ** reconnect.current++)
      clearTimeout(timer)
      timer = window.setTimeout(() => void connect(), delay)
    }
    reconnectNow.current = () => { reconnect.current = 0; void connect() }
    void connect()

    const ro = new ResizeObserver(() => {
      if (!host.current || host.current.clientWidth === 0) return
      try { f.fit(); sendSize() } catch { /* ignore */ }
    })
    ro.observe(host.current!)
    const onVis = () => {
      if (document.visibilityState === 'visible' && !disposed) {
        reconnect.current = 0
        void connect()
      }
    }
    document.addEventListener('visibilitychange', onVis)
    return () => {
      disposed = true
      clearTimeout(timer)
      reconnectNow.current = () => {}
      document.removeEventListener('visibilitychange', onVis)
      ro.disconnect()
      ws.current?.close()
      x.dispose()
    }
  }, [id])

  useEffect(() => {
    if (!term.current) return
    term.current.options.fontSize = font
    localStorage.setItem(FONT_KEY, String(font))
    try { fit.current?.fit(); sendSize() } catch { /* ignore */ }
  }, [font])

  const key = (k: typeof KEYS[number]) => {
    haptic.tap()
    if (k.mod) {
      setMod(m => (m === k.mod ? '' : k.mod!))
      term.current?.focus()
      return
    }
    send(applyMod(k.seq!))
    term.current?.focus()
  }

  const paste = async () => {
    try {
      const text = await navigator.clipboard.readText()
      if (text) send(text)
    } catch {
      const text = window.prompt(t('term.paste_prompt')) ?? ''
      if (text) send(text)
    }
    term.current?.focus()
  }

  return (
    <div class="term-wrap">
      <div class="term-toolbar">
        {state === 'closed' ? (
          <button type="button" class={`term-state ${state}`} onClick={() => reconnectNow.current()}>{t('term.closed')} · {t('term.reconnect')}</button>
        ) : (
          <span class={`term-state ${state}`}>{t('term.' + state)}</span>
        )}
        <span class="spacer" />
        <button type="button" class="icon-btn" onClick={() => setFont(f => Math.max(9, f - 1))} title="A-">A−</button>
        <button type="button" class="icon-btn" onClick={() => setFont(f => Math.min(22, f + 1))} title="A+">A+</button>
        <button type="button" class="icon-btn" onClick={paste} title={t('term.paste')}>📋</button>
        <button type="button" class="icon-btn" onClick={() => { if (!toggleFullscreen()) toast(t('term.no_fullscreen')) }} title="⛶">⛶</button>
      </div>
      <div class="term-host" ref={host} onClick={() => term.current?.focus()} />
      <div class="keybar">
        {KEYS.map(k => (
          <button type="button" class={`key ${k.mod && mod === k.mod ? 'on' : ''}`} onPointerDown={e => e.preventDefault()} onClick={() => key(k)}>
            {k.label}
          </button>
        ))}
      </div>
    </div>
  )
}
