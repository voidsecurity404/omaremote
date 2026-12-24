import { Terminal as XTerm } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import type { ComponentChildren } from 'preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import { ApiError, del, elevate, errorText, get, openSocket, post, put, syncSession, uploadFile } from '../api'
import { readScreen, sameAsk, type Ask, type ClaudeScreen } from '../claudeScreen'
import { Button, Empty, Sheet, Spinner } from '../components/ui'
import { t } from '../i18n'
import { toast, copyText } from '../state'
import { confirmDialog, haptic, toggleFullscreen } from '../telegram'
import type { TermInfo } from '../types'
import { ChangesSheet, useChanges } from './Changes'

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

interface Key { label: string; seq?: string; mod?: 'ctrl' | 'alt' }

const KEYS: Key[] = [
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

// What Claude Code is driven with: answering its questions, stopping it,
// switching its permission mode.
const CLAUDE_KEYS: Key[] = [
  { label: 'Esc', seq: '\x1b' },
  { label: '↑', seq: '\x1b[A' },
  { label: '↓', seq: '\x1b[B' },
  { label: '⏎', seq: '\r' },
  { label: '1', seq: '1' },
  { label: '2', seq: '2' },
  { label: '3', seq: '3' },
  { label: '⇧Tab', seq: '\x1b[Z' },
  { label: 'Tab', seq: '\t' },
  { label: '/', seq: '/' },
  { label: '⌫', seq: '\x7f' },
  { label: '^C', seq: '\x03' },
  { label: '^O', seq: '\x0f' },
  { label: '←', seq: '\x1b[D' },
  { label: '→', seq: '\x1b[C' },
  { label: 'PgUp', seq: '\x1b[5~' },
  { label: 'PgDn', seq: '\x1b[6~' },
]

/**
 * Lets a finger scroll full-screen programs. xterm.js scrolls its own history
 * by touch, but Claude Code, vim or less keep the text to themselves and only
 * scroll on the mouse wheel, so the finger is turned into wheel steps, one
 * per line, and coasts a little when lifted. Returns the cleanup.
 */
function touchWheel(host: HTMLElement, x: XTerm): () => void {
  let id = -1
  let px = 0, py = 0, startY = 0
  let moved = false
  let rest = 0 // pixels not yet turned into a line
  let speed = 0 // pixels per ms
  let at = 0
  let raf = 0

  const wheel = (dy: number) => {
    const screen = host.querySelector('.xterm-screen')
    if (!screen) return
    const line = Math.max(8, screen.clientHeight / x.rows)
    rest += dy
    const n = Math.trunc(rest / line)
    rest -= n * line
    // The program places the wheel by the pointer: keep it on the screen.
    const b = screen.getBoundingClientRect()
    const clientX = Math.min(Math.max(px, b.left + 1), b.right - 1)
    const clientY = Math.min(Math.max(py, b.top + 1), b.bottom - 1)
    for (let i = 0; i < Math.abs(n); i++) {
      screen.dispatchEvent(new WheelEvent('wheel', { deltaY: -Math.sign(n), deltaMode: WheelEvent.DOM_DELTA_LINE, clientX, clientY, bubbles: true, cancelable: true }))
    }
  }
  const stop = () => { cancelAnimationFrame(raf); raf = 0 }
  const start = (e: TouchEvent) => {
    stop()
    id = -1
    if (e.touches.length !== 1) return
    if (x.buffer.active.type !== 'alternate' && x.modes.mouseTrackingMode === 'none') return
    const p = e.touches[0]
    id = p.identifier
    px = p.clientX
    py = startY = p.clientY
    at = e.timeStamp
    moved = false
    rest = speed = 0
  }
  const move = (e: TouchEvent) => {
    const p = [...e.touches].find(q => q.identifier === id)
    if (!p) return
    e.stopPropagation()
    if (!moved && Math.abs(p.clientY - startY) < 6) return // still a tap
    moved = true
    if (e.cancelable) e.preventDefault()
    const dy = p.clientY - py
    const dt = Math.max(1, e.timeStamp - at)
    speed = 0.6 * (dy / dt) + 0.4 * speed
    px = p.clientX
    py = p.clientY
    at = e.timeStamp
    wheel(dy)
  }
  const end = (e: TouchEvent) => {
    if (id < 0 || [...e.touches].some(q => q.identifier === id)) return
    id = -1
    if (!moved || e.type === 'touchcancel' || e.timeStamp - at > 60) return
    let last = performance.now()
    const coast = (now: number) => {
      const dt = Math.min(50, Math.max(0, now - last))
      last = now
      wheel(speed * dt)
      speed *= Math.exp(-dt / 250)
      raf = Math.abs(speed) > 0.05 ? requestAnimationFrame(coast) : 0
    }
    raf = requestAnimationFrame(coast)
  }
  host.addEventListener('touchstart', start, { capture: true, passive: true })
  host.addEventListener('touchmove', move, { capture: true, passive: false })
  host.addEventListener('touchend', end, { capture: true })
  host.addEventListener('touchcancel', end, { capture: true })
  return () => {
    stop()
    host.removeEventListener('touchstart', start, { capture: true })
    host.removeEventListener('touchmove', move, { capture: true })
    host.removeEventListener('touchend', end, { capture: true })
    host.removeEventListener('touchcancel', end, { capture: true })
  }
}

/** The rows on the screen right now. */
function screenRows(x: XTerm): string[] {
  const b = x.buffer.active
  return Array.from({ length: x.rows }, (_, i) => b.getLine(b.baseY + i)?.translateToString(true) ?? '')
}

/** What the terminal shows and has kept, as plain text. */
function termText(x: XTerm): string {
  const b = x.buffer.active
  const lines: string[] = []
  for (let i = Math.max(0, b.length - 1000); i < b.length; i++) {
    const l = b.getLine(i)
    if (!l) continue
    if (l.isWrapped && lines.length) lines[lines.length - 1] += l.translateToString(true)
    else lines.push(l.translateToString(true))
  }
  return lines.join('\n').trim()
}

export function TerminalPage() {
  const [list, setList] = useState<TermInfo[] | null>(null)
  const [active, setActive] = useState<string>('')
  const [error, setError] = useState('')

  const refresh = async (select?: string) => {
    try {
      const l = (await get<TermInfo[]>('terminals')).filter(x => !x.kind)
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
    try {
      await del(`terminals/${id}`)
      if (id === active) setActive('')
    } catch (e) {
      const m = errorText(e)
      if (m) toast(m, 'err')
    }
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

/**
 * One attached terminal. With `claude` it gets Claude's keys and a message
 * box: phone keyboards (autocorrect, voice, swipe) work in a text field, not
 * in the terminal itself.
 */
export function TermView({ id, onExit, claude, toolbar }: { id: string; onExit: () => void; claude?: boolean; toolbar?: ComponentChildren }) {
  const keys: Key[] = claude ? CLAUDE_KEYS : KEYS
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
  const [texts, setTexts] = useState<{ answer: string; screen: string } | null>(null)
  // Whether somebody is looking: Claude's news go to the chat otherwise.
  const looking = useRef(true)
  const sendLooking = () => {
    const s = ws.current
    if (claude && s?.readyState === WebSocket.OPEN) s.send(JSON.stringify({ t: 'watch', on: looking.current && document.visibilityState === 'visible' }))
  }

  const [seen, setSeen] = useState<ClaudeScreen>({ working: false, ask: null })
  const changes = useChanges()
  const [showChanges, setShowChanges] = useState(false)
  // Files change while Claude works: look again when it stops or asks.
  useEffect(() => { if (claude && state === 'open' && !seen.working) void changes.refresh() }, [claude, state, seen.working, !!seen.ask])

  // Answers the question on the screen. It is read again first: a tap meant
  // for one question must never answer the next.
  const answer = async (ask: Ask, i: number) => {
    const now = () => (term.current ? readScreen(screenRows(term.current)).ask : null)
    const cur = now()
    if (!cur || !sameAsk(ask, cur)) return
    haptic.tap()
    const o = cur.options[i]
    if (o.n > 0 && o.n < 10 && !cur.enter) {
      send(String(o.n))
      return
    }
    const steps = i - cur.at
    for (let k = 0; k < Math.abs(steps); k++) {
      send(steps > 0 ? '\x1b[B' : '\x1b[A')
      await new Promise(r => setTimeout(r, 40))
    }
    // Enter only once the ❯ is seen at the right place.
    for (let k = 0; k < 40; k++) {
      const a = now()
      if (!a || !sameAsk(ask, a)) return
      if (a.at === i) {
        send('\r')
        return
      }
      await new Promise(r => setTimeout(r, 50))
    }
    toast(t('claude.ask_failed'), 'err')
  }

  const showText = async () => {
    const screen = term.current ? termText(term.current) : ''
    let answer = ''
    if (claude) {
      try { answer = (await get<{ text: string }>('claude/answer')).text } catch { /* the screen will do */ }
    }
    setTexts({ answer, screen })
  }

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
    const untouch = touchWheel(host.current!, x)

    // Claude redraws in pieces: a reading counts when the next one agrees.
    let last = ''
    let look = 0
    const read = () => {
      look = 0
      const s = readScreen(screenRows(x))
      const j = JSON.stringify(s)
      if (j === last) setSeen(old => (JSON.stringify(old) === j ? old : s))
      else {
        last = j
        look = window.setTimeout(read, 120)
      }
    }
    if (claude) x.onWriteParsed(() => { if (!look) look = window.setTimeout(read, 120) })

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
        sendLooking()
        reconnect.current = 0
        x.reset()
        try { f.fit() } catch { /* ignore */ }
        if (claude) {
          // A changed size makes Claude redraw: the replayed output may have
          // been drawn for another width.
          s.send(JSON.stringify({ t: 'resize', cols: x.cols, rows: Math.max(3, x.rows - 1) }))
          window.setTimeout(sendSize, 200)
        } else {
          sendSize()
          x.focus()
        }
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
    // Off the screen while another tab of the panel is open.
    const io = new IntersectionObserver(es => {
      looking.current = es[es.length - 1].isIntersecting
      sendLooking()
    })
    io.observe(host.current!)
    const onVis = () => {
      sendLooking()
      if (document.visibilityState === 'visible' && !disposed) {
        reconnect.current = 0
        void connect()
      }
    }
    document.addEventListener('visibilitychange', onVis)
    return () => {
      disposed = true
      clearTimeout(timer)
      clearTimeout(look)
      reconnectNow.current = () => {}
      document.removeEventListener('visibilitychange', onVis)
      ro.disconnect()
      io.disconnect()
      ws.current?.close()
      untouch()
      x.dispose()
    }
  }, [id])

  useEffect(() => {
    if (!term.current) return
    term.current.options.fontSize = font
    localStorage.setItem(FONT_KEY, String(font))
    try { fit.current?.fit(); sendSize() } catch { /* ignore */ }
  }, [font])

  const key = (k: Key) => {
    haptic.tap()
    if (k.mod) {
      setMod(m => (m === k.mod ? '' : k.mod!))
      term.current?.focus()
      return
    }
    send(applyMod(k.seq!))
    if (!claude) term.current?.focus() // it would open the phone's keyboard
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

  // Pasted as one block, so new lines stay in the message; Enter follows
  // separately or Claude would take it as part of the paste.
  const submit = (text: string): boolean => {
    if (ws.current?.readyState !== WebSocket.OPEN) {
      toast(t('term.closed'), 'err')
      return false
    }
    send('\x1b[200~' + text.replace(/\x1b/g, '').replace(/\r\n?/g, '\n') + '\x1b[201~')
    window.setTimeout(() => send('\r'), 150)
    term.current?.scrollToBottom()
    return true
  }

  return (
    <div class={`term-wrap ${claude ? 'claude' : ''}`}>
      <div class="term-toolbar">
        {state === 'closed' ? (
          <button type="button" class={`term-state ${state}`} onClick={() => reconnectNow.current()}>{t('term.closed')} · {t('term.reconnect')}</button>
        ) : (
          <span class={`term-state ${state}`} title={t('term.' + state)}>{t('term.' + state)}</span>
        )}
        {toolbar}
        {claude && changes.list.length > 0 && <button type="button" class="icon-btn changes-btn" onClick={() => { setShowChanges(true); void changes.refresh() }} title={t('changes.title')} aria-label={t('changes.title')}>✏️ {changes.list.length}</button>}
        <span class="spacer" />
        <button type="button" class="icon-btn" onClick={() => setFont(f => Math.max(9, f - 1))} title="A-">A−</button>
        <button type="button" class="icon-btn" onClick={() => setFont(f => Math.min(22, f + 1))} title="A+">A+</button>
        <button type="button" class="icon-btn" onClick={showText} title={t('term.text')} aria-label={t('term.text')}>📄</button>
        <button type="button" class="icon-btn" onClick={paste} title={t('term.paste')}>📋</button>
        <button type="button" class="icon-btn" onClick={() => { if (!toggleFullscreen()) toast(t('term.no_fullscreen')) }} title="⛶">⛶</button>
      </div>
      <div class="term-stage">
        <div class="term-host" ref={host} onClick={() => term.current?.focus()} />
        {seen.ask && state === 'open' && <AskPanel key={seen.ask.title + seen.ask.detail + seen.ask.options.map(o => o.label).join()} ask={seen.ask} onPick={answer} />}
      </div>
      <div class="keybar">
        {keys.map(k => (
          <button type="button" class={`key ${k.mod && mod === k.mod ? 'on' : ''}`} onPointerDown={e => e.preventDefault()} onClick={() => key(k)}>
            {k.label}
          </button>
        ))}
      </div>
      {claude && <Composer onSend={submit} working={seen.working && state === 'open'} asking={!!seen.ask} onStop={() => { haptic.tap(); send('\x1b') }} />}
      {showChanges && <ChangesSheet list={changes.list} onClose={() => setShowChanges(false)} onChange={changes.refresh} />}
      <Sheet open={!!texts} onClose={() => setTexts(null)} title={`📄 ${t('term.text')}`}>
        {texts && (
          <div class="sheet-body">
            {texts.answer && (
              <>
                <div class="text-head"><b>{t('claude.answer')}</b><Button small onClick={() => copyText(texts.answer)}>{t('clip.copy')}</Button></div>
                <pre class="output">{texts.answer}</pre>
              </>
            )}
            <div class="text-head"><b>{t('term.screen')}</b><Button small onClick={() => copyText(texts.screen)}>{t('clip.copy')}</Button></div>
            <pre class="output">{texts.screen}</pre>
          </div>
        )}
      </Sheet>
    </div>
  )
}

const DRAFT_KEY = 'omaremote.claudeDraft'

/** Claude's question with a big button for every answer. It lies over the
 * question itself, so the terminal keeps its size. */
function AskPanel({ ask, onPick }: { ask: Ask; onPick: (ask: Ask, i: number) => Promise<void> }) {
  const [small, setSmall] = useState(false)
  const [busy, setBusy] = useState(false)
  // It may appear under a finger that was going elsewhere.
  const born = useRef(Date.now())
  const pick = async (i: number) => {
    if (busy || Date.now() - born.current < 400) return
    setBusy(true)
    await onPick(ask, i)
    window.setTimeout(() => setBusy(false), 300)
  }
  return (
    <div class={`ask ${small ? 'small' : ''}`}>
      <button type="button" class="ask-title" onClick={() => setSmall(s => !s)} aria-expanded={!small}>
        <span>{ask.title || t('claude.ask')}</span><span class="ask-fold">{small ? '▴' : '▾'}</span>
      </button>
      {!small && ask.detail && <pre class="ask-detail">{ask.detail}</pre>}
      {!small && ask.options.map((o, i) => (
        <button type="button" class={`ask-option ${i === ask.at ? 'at' : ''}`} disabled={busy} onClick={() => pick(i)}>
          {o.checked !== undefined && <span class="ask-tick">{o.checked ? '☑' : '☐'}</span>}
          <span><b>{o.label}</b>{o.hint && <small>{o.hint}</small>}</span>
        </button>
      ))}
    </div>
  )
}

// Claude Code's own commands, sent with one tap.
const COMMANDS = ['compact', 'model', 'rewind', 'context', 'review', 'init']

function Composer({ onSend, working, asking, onStop }: { onSend: (text: string) => boolean; working: boolean; asking: boolean; onStop: () => void }) {
  // Kept until sent: the phone may close the panel at any moment.
  const [text, setText] = useState(() => localStorage.getItem(DRAFT_KEY) ?? '')
  const [busy, setBusy] = useState(false)
  const picker = useRef<HTMLInputElement>(null)
  const box = useRef<HTMLTextAreaElement>(null)
  const [prompts, setPrompts] = useState<string[] | null>(null)
  const openPrompts = async () => {
    try {
      setPrompts(await get<string[] | null>('claude/prompts') ?? [1, 2, 3, 4].map(n => t(`claude.prompt${n}`)))
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }
  const savePrompts = async (list: string[]) => {
    try {
      await put('claude/prompts', list)
      setPrompts(list)
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }
  useEffect(() => {
    if (text) localStorage.setItem(DRAFT_KEY, text)
    else localStorage.removeItem(DRAFT_KEY)
    const el = box.current!
    el.style.height = 'auto'
    el.style.height = `${el.scrollHeight + 2}px`
  }, [text])
  const submit = () => {
    if (!text.trim() || !onSend(text.trim())) return
    haptic.tap()
    setText('')
  }
  // Files go to the computer's upload folder; Claude gets their paths.
  const attach = async (files: FileList | null) => {
    if (!files?.length) return
    setBusy(true)
    for (const f of Array.from(files)) {
      try {
        const p = await uploadFile(f)
        setText(v => `${v}${v && !/\s$/.test(v) ? ' ' : ''}${/\s/.test(p) ? `"${p}"` : p} `)
      } catch (e) {
        const m = errorText(e)
        if (m) toast(`${f.name}: ${m}`, 'err')
      }
    }
    setBusy(false)
    if (picker.current) picker.current.value = ''
  }
  return (
    <div class="composer">
      <input ref={picker} type="file" multiple hidden onChange={e => attach((e.target as HTMLInputElement).files)} />
      <button type="button" class="attach" disabled={busy} onClick={() => picker.current?.click()} aria-label={t('claude.attach')} title={t('claude.attach')}>{busy ? <span class="spinner" /> : '📎'}</button>
      <button type="button" class="attach" onClick={openPrompts} aria-label={t('claude.prompts')} title={t('claude.prompts')}>⚡</button>
      <Sheet open={!!prompts} onClose={() => setPrompts(null)} title={`⚡ ${t('claude.prompts')}`}>
        <div class="sheet-body">
          <div class="commands">
            {COMMANDS.map(c => (
              <button type="button" disabled={asking} onClick={() => { if (onSend('/' + c)) { haptic.tap(); setPrompts(null) } }}><b>/{c}</b><small>{t('claude.cmd_' + c)}</small></button>
            ))}
          </div>
          {prompts?.map((p, i) => (
            <div class="prompt">
              <button type="button" onClick={() => { haptic.tap(); setText(v => (v.trim() ? `${v.trimEnd()}\n${p}` : p)); setPrompts(null) }}>{p}</button>
              <button type="button" class="icon-btn" aria-label={t('delete')} onClick={() => savePrompts(prompts.filter((_, j) => j !== i))}>🗑</button>
            </div>
          ))}
          <Button block disabled={!text.trim() || !!prompts?.includes(text.trim())} onClick={() => savePrompts([...(prompts ?? []), text.trim()])}>＋ {t('claude.prompt_save')}</Button>
          <p class="muted small">{t('claude.prompt_hint')}</p>
        </div>
      </Sheet>
      <textarea ref={box} rows={1} value={text} placeholder={t('claude.placeholder')} onInput={e => setText((e.target as HTMLTextAreaElement).value)} />
      {working && !text.trim() ? (
        <button type="button" class="send stop" onPointerDown={e => e.preventDefault()} onClick={onStop} aria-label={t('claude.stop')} title={t('claude.stop')}>⏹</button>
      ) : <button type="button" class="send" disabled={busy || !text.trim()} onPointerDown={e => e.preventDefault()} onClick={submit} aria-label={t('claude.send')} title={t('claude.send')}>➤</button>}
    </div>
  )
}
