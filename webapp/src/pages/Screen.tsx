import { useEffect, useRef, useState } from 'preact/hooks'
import { blob, elevate, errorText, get, openSocket, post, syncSession } from '../api'
import { Button, Card, Field, Segmented, Tile } from '../components/ui'
import { t } from '../i18n'
import { toast } from '../state'
import { haptic, download } from '../telegram'
import type { Client, InputCaps, Monitor, WindowsState } from '../types'

type Quality = 'low' | 'mid' | 'high'
const QUALITY: Record<Quality, { fps: number; quality: number; scale: number }> = {
  low: { fps: 1, quality: 40, scale: 0.45 },
  mid: { fps: 3, quality: 55, scale: 0.6 },
  high: { fps: 6, quality: 75, scale: 0.9 },
}

export function ScreenPage() {
  const [monitors, setMonitors] = useState<Monitor[]>([])
  const [output, setOutput] = useState('')
  const [img, setImg] = useState<string | null>(null)
  const [live, setLive] = useState(false)
  const [quality, setQuality] = useState<Quality>('mid')
  const [fpsShown, setFpsShown] = useState(0)
  const [caps, setCaps] = useState<InputCaps | null>(null)
  const [text, setText] = useState('')
  const [wins, setWins] = useState<WindowsState | null>(null)
  const [pointerMode, setPointerMode] = useState<'off' | 'move' | 'click'>('off')
  const ws = useRef<WebSocket | null>(null)
  const urlRef = useRef<string | null>(null)
  const gone = useRef(false)

  useEffect(() => {
    get<Monitor[]>('monitors').then(m => setMonitors(m ?? [])).catch(() => {})
    get<InputCaps>('input').then(setCaps).catch(() => {})
    loadWins()
    return () => {
      gone.current = true
      ws.current?.close()
      if (urlRef.current) URL.revokeObjectURL(urlRef.current)
    }
  }, [])

  const show = (b: Blob) => {
    const u = URL.createObjectURL(b)
    if (urlRef.current) URL.revokeObjectURL(urlRef.current)
    urlRef.current = u
    setImg(u)
  }

  const shot = async (window = false) => {
    try {
      const q = new URLSearchParams({ format: 'jpeg', quality: '85' })
      if (window) q.set('window', '1')
      else if (output) q.set('output', output)
      show(await blob('screenshot?' + q.toString()))
      haptic.ok()
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }

  const original = async () => {
    try {
      const q = new URLSearchParams({ format: 'png' })
      if (output) q.set('output', output)
      const b = await blob('screenshot?' + q.toString())
      const u = URL.createObjectURL(b)
      download(u, `screenshot-${Date.now()}.png`)
      setTimeout(() => URL.revokeObjectURL(u), 60000)
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }

  const toTelegram = async () => {
    try {
      await post('screenshot/telegram' + (output ? `?output=${encodeURIComponent(output)}` : ''))
      toast(t('screen.sent'), 'ok')
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }

  const startLive = async () => {
    const q = QUALITY[quality]
    const params = new URLSearchParams({ fps: String(q.fps), quality: String(q.quality), scale: String(q.scale) })
    if (output) params.set('output', output)
    try {
      if (ws.current) return
      // The handshake cannot renew the token or unlock: do it first.
      await syncSession()
      const s = await openSocket('ws/screen?' + params.toString())
      if (gone.current) {
        s.close() // the page was left meanwhile: do not stream unseen
        return
      }
      ws.current = s
      let opened = false
      let frames = 0
      let since = performance.now()
      s.onmessage = ev => {
        if (typeof ev.data === 'string') {
          const m = JSON.parse(ev.data)
          if (m.t === 'error') toast(m.error, 'err')
          return
        }
        show(new Blob([ev.data as ArrayBuffer], { type: 'image/jpeg' }))
        frames++
        const now = performance.now()
        if (now - since > 2000) {
          setFpsShown(Math.round((frames * 10000) / (now - since)) / 10)
          frames = 0
          since = now
        }
        s.send(JSON.stringify({ t: 'ack' }))
      }
      s.onclose = () => {
        // stopLive() lets go of the socket first: no error for a deliberate stop.
        const mine = ws.current === s
        if (mine) ws.current = null
        setLive(false)
        if (mine && !opened) toast(t('screen.live_failed'), 'err')
      }
      s.onopen = () => { opened = true; setLive(true); haptic.ok() }
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }

  const stopLive = () => {
    ws.current?.close()
    ws.current = null
    setLive(false)
  }

  useEffect(() => {
    const s = ws.current
    if (s && s.readyState === WebSocket.OPEN) {
      s.send(JSON.stringify({ t: 'opts', ...QUALITY[quality], output }))
    }
  }, [quality, output])

  // Typed text goes to the window with keyboard focus: show which one, and
  // let it be changed, so text never vanishes into a window nobody watches.
  const loadWins = () => get<WindowsState>('windows').then(setWins).catch(() => {})
  const focusWin = async (address: string) => {
    try {
      await post('windows', { action: 'focus', address })
    } catch (e) {
      const m = errorText(e)
      if (m) toast(m, 'err')
    }
    await loadWins()
  }
  const winLabel = (c: Client) => `${c.class || '?'} — ${c.title || ''}`.slice(0, 70)

  const input = async (body: Record<string, unknown>): Promise<boolean> => {
    try {
      const r = await post<{ window?: string }>('input', body)
      haptic.tap()
      if (body.type === 'text') toast(r?.window ? t('screen.typed_into', r.window) : t('screen.typed'), 'ok')
      loadWins()
      return true
    } catch (e) {
      const m = errorText(e)
      if (m) toast(m, 'err')
      return false
    }
  }
  // The text stays in the field when it could not be typed.
  const typeText = async () => {
    if (text && await input({ type: 'text', text })) setText('')
  }

  const onImageTap = async (e: MouseEvent) => {
    if (pointerMode === 'off') return
    const el = e.currentTarget as HTMLImageElement
    const r = el.getBoundingClientRect()
    const x = (e.clientX - r.left) / r.width
    const y = (e.clientY - r.top) / r.height
    if (!(await elevate())) return
    const target = output || monitors.find(m => m.focused)?.name || ''
    await input({ type: pointerMode === 'click' ? 'click' : 'move', x, y, output: target, button: 'left' })
  }

  const camera = async () => {
    try {
      show(await blob('camera', 'POST'))
      haptic.ok()
    } catch (e) {
      const m = errorText(e)
      if (m) toast(m, 'err')
    }
  }

  const record = async (seconds: number) => {
    try {
      await post('record', { seconds, output })
      toast(t('screen.recording', String(seconds)), 'ok')
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }

  return (
    <div class="page">
      {monitors.length > 1 && (
        <Segmented value={output} onChange={setOutput} options={[{ value: '', label: t('screen.all') }, ...monitors.map(m => ({ value: m.name, label: m.name }))]} />
      )}
      <div class={`viewer ${live ? 'live' : ''} ${pointerMode !== 'off' ? 'pointer' : ''}`}>
        {img ? <img src={img} alt="" onClick={onImageTap} /> : <div class="viewer-empty">{t('screen.empty')}</div>}
        {live && <span class="live-badge">● LIVE {fpsShown ? `${fpsShown} fps` : ''}</span>}
      </div>
      <div class="row-buttons">
        {live ? (
          <Button kind="danger" onClick={stopLive}>⏹ {t('screen.stop')}</Button>
        ) : (
          <Button kind="primary" onClick={startLive}>▶ {t('screen.live')}</Button>
        )}
        <Button onClick={() => shot(false)}>📸 {t('screen.shot')}</Button>
        <Button onClick={() => shot(true)}>🪟</Button>
      </div>
      <Segmented value={quality} onChange={setQuality} options={[{ value: 'low', label: t('screen.q_low') }, { value: 'mid', label: t('screen.q_mid') }, { value: 'high', label: t('screen.q_high') }]} />

      <div class="tiles">
        <Tile icon="📤" label={t('screen.to_tg')} onClick={toTelegram} />
        <Tile icon="📎" label={t('screen.original')} onClick={original} />
        <Tile icon="📷" label={t('screen.camera')} onClick={camera} />
        <Tile icon="🎥" label="10s" onClick={() => record(10)} />
        <Tile icon="🎥" label="30s" onClick={() => record(30)} />
        <Tile icon="🎥" label="60s" onClick={() => record(60)} />
      </div>

      {caps && (caps.keyboard || caps.pointer) && (
        <Card title={`⌨️ ${t('screen.remote')}`}>
          {caps.pointer && (
            <>
              <Segmented value={pointerMode} onChange={setPointerMode} options={[
                { value: 'off', label: t('screen.tap_off') },
                { value: 'move', label: t('screen.tap_move') },
                ...(caps.click ? [{ value: 'click' as const, label: t('screen.tap_click') }] : []),
              ]} />
              {!caps.click && caps.hint && <p class="muted small">{t('screen.click_hint')}</p>}
            </>
          )}
          {caps.keyboard && (
            <>
              {wins && wins.clients.length > 0 && (
                <label class="field">
                  <span class="field-label">{t('screen.type_target')}</span>
                  <select class="target" value={wins.active} onFocus={loadWins} onChange={e => focusWin((e.target as HTMLSelectElement).value)}>
                    {!wins.clients.some(c => c.address === wins.active) && <option value="">{t('screen.no_focus')}</option>}
                    {wins.clients.filter(c => c.workspace.id > 0 || c.address === wins.active).map(c => (
                      <option value={c.address}>{winLabel(c)}</option>
                    ))}
                  </select>
                </label>
              )}
              <p class="muted small">{t('screen.type_hint')}</p>
              <div class="inline-form">
                <Field value={text} onInput={setText} placeholder={t('screen.type')} onEnter={typeText} />
                <Button kind="primary" onClick={typeText}>➤</Button>
              </div>
              <div class="keybar wrap">
                {[['⏎', 'Return'], ['Esc', 'Escape'], ['Tab', 'Tab'], ['⌫', 'BackSpace'], ['↑', 'Up'], ['↓', 'Down'], ['←', 'Left'], ['→', 'Right'], ['Space', 'space'],
                  ['Ctrl+C', 'ctrl+c'], ['Ctrl+V', 'ctrl+v'], ['Ctrl+Z', 'ctrl+z'], ['Alt+Tab', 'alt+Tab'], ['Super', 'Super_L'], ['Super+Q', 'super+q'], ['F5', 'F5'],
                  ['🔊+', 'XF86AudioRaiseVolume'], ['🔉−', 'XF86AudioLowerVolume'], ['⏯', 'XF86AudioPlay']].map(([label, combo]) => (
                  <button type="button" class="key" onClick={() => input({ type: 'key', combo })}>{label}</button>
                ))}
              </div>
            </>
          )}
        </Card>
      )}
    </div>
  )
}
