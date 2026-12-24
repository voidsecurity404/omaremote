import { useEffect, useState } from 'preact/hooks'
import { del, errorText, get, post } from '../api'
import { Button, Card, Empty, ErrorBox, Field, Row, Segmented, Sheet, Spinner, Tile } from '../components/ui'
import { bytes, clock } from '../format'
import { t } from '../i18n'
import { poll, toast } from '../state'
import { confirmDialog, haptic, popup } from '../telegram'
import type { Nav } from '../app'
import type { Proc, SystemInfo } from '../types'

export function PowerPage() {
  const [info, setInfo] = useState<SystemInfo | null>(null)
  const [custom, setCustom] = useState('')
  const load = () => get<SystemInfo>('system').then(setInfo).catch(() => {})
  useEffect(() => poll(load, 5000), [])

  const run = async (action: string) => {
    let warn = ''
    if ((action === 'reboot' || action === 'shutdown') && info?.disk_encrypted) warn = '\n\n' + t('power.luks')
    if (action === 'suspend' || action === 'hibernate' || action === 'shutdown') warn += '\n\n' + t('power.offline')
    if (action !== 'lock') {
      const id = await popup(t('power.' + action + '_title'), t('power.confirm') + warn, [
        { id: 'go', type: 'destructive', text: t('power.' + action + '_title') },
        { id: '', type: 'cancel' },
      ])
      if (id !== 'go') return
    }
    try {
      await post('power', { action })
      haptic.ok()
      toast(action === 'lock' ? t('power.locked') : t('power.started'), 'ok')
    } catch (e) {
      const m = errorText(e)
      if (m) toast(m, 'err')
    }
  }

  const schedule = async (action: string, minutes: number) => {
    if (!minutes || minutes <= 0) return
    try {
      await post('power', { action, delay_seconds: Math.max(1, Math.round(minutes * 60)) })
      toast(t('power.scheduled_ok'), 'ok')
      void load()
    } catch (e) {
      const m = errorText(e)
      if (m) toast(m, 'err')
    }
  }

  return (
    <div class="page">
      {info?.pending_power && (
        <div class="banner info">
          <span>⏰</span>
          <span>{t('dash.pending', t('power.' + info.pending_power.action), clock(info.pending_power.at))}</span>
          <Button small onClick={async () => {
            try { await del('power'); toast(t('power.cancelled'), 'ok') } catch (e) { toast(errorText(e), 'err') }
            void load()
          }}>{t('cancel')}</Button>
        </div>
      )}
      <div class="tiles">
        <Tile icon="🔒" label={t('power.lock_title')} onClick={() => run('lock')} />
        <Tile icon="😴" label={t('power.suspend_title')} onClick={() => run('suspend')} />
        {info?.can_hibernate && <Tile icon="💤" label={t('power.hibernate_title')} onClick={() => run('hibernate')} />}
        <Tile icon="🔄" label={t('power.reboot_title')} onClick={() => run('reboot')} danger />
        <Tile icon="⏻" label={t('power.shutdown_title')} onClick={() => run('shutdown')} danger />
        <Tile icon="🚪" label={t('power.logout_title')} onClick={() => run('logout')} danger />
      </div>
      <Card title={`⏱ ${t('power.schedule')}`}>
        <div class="chips">
          {[5, 15, 30, 60, 120].map(m => <Button small onClick={() => schedule('shutdown', m)}>{m < 60 ? `${m}m` : `${m / 60}h`}</Button>)}
        </div>
        <div class="inline-form">
          <Field value={custom} onInput={setCustom} inputMode="numeric" placeholder={t('power.minutes')} />
          <Button onClick={() => schedule('shutdown', Number(custom))}>⏻</Button>
          <Button onClick={() => schedule('reboot', Number(custom))}>🔄</Button>
          <Button onClick={() => schedule('suspend', Number(custom))}>😴</Button>
        </div>
      </Card>
      {info?.disk_encrypted && <p class="muted small">🔐 {t('power.luks')}</p>}
    </div>
  )
}

export function ProcessesPage() {
  const [sort, setSort] = useState<'cpu' | 'mem'>('cpu')
  const [list, setList] = useState<Proc[] | null>(null)
  const [error, setError] = useState('')
  const [filter, setFilter] = useState('')
  const [mine, setMine] = useState(false)

  const load = async () => {
    try {
      setList(await get<Proc[]>(`processes?sort=${sort}&limit=200`))
      setError('')
    } catch (e) {
      setError(errorText(e))
    }
  }
  useEffect(() => poll(load, 3000), [sort])

  const [selected, setSelected] = useState<Proc | null>(null)
  const watch = async (p: Proc) => {
    try {
      await post(`processes/${p.pid}/watch`)
      setSelected(null)
      toast(t('ps.watching'), 'ok')
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }
  const kill = async (p: Proc, force: boolean) => {
    if (force && !(await confirmDialog(t('ps.kill_q', p.name)))) return
    try {
      await post(`processes/${p.pid}/kill`, { force })
      setSelected(null)
      toast(t('ps.signalled'), 'ok')
      setTimeout(load, 500)
    } catch (e) {
      const m = errorText(e)
      if (m) toast(m, 'err')
    }
  }

  if (!list && !error) return <Spinner label={t('loading')} />
  const shown = (list ?? []).filter(p => (!mine || p.own) && (!filter || p.name.toLowerCase().includes(filter.toLowerCase()) || String(p.pid) === filter))
  return (
    <div class="page">
      <Segmented value={sort} onChange={setSort} options={[{ value: 'cpu', label: 'CPU' }, { value: 'mem', label: 'RAM' }]} />
      <div class="inline-form">
        <Field value={filter} onInput={setFilter} placeholder={t('ps.search')} />
        <Button small onClick={() => setMine(m => !m)}>{mine ? '👤' : '👥'}</Button>
      </div>
      {error && <ErrorBox error={error} onRetry={load} />}
      <div class="proc-list">
        <div class="proc head"><span>PID</span><span>{t('ps.name')}</span><span>CPU</span><span>RAM</span></div>
        {shown.map(p => (
          <button type="button" class={`proc ${p.own ? '' : 'other'}`} onClick={() => { haptic.tap(); setSelected(p) }}>
            <span class="mono">{p.pid}</span>
            <span class="proc-name">{p.name}<small>{p.user}</small></span>
            <span class={p.cpu > 50 ? 'hot' : ''}>{p.cpu.toFixed(1)}</span>
            <span>{bytes(p.rss, 0)}</span>
          </button>
        ))}
        {shown.length === 0 && <Empty>{t('ps.none')}</Empty>}
      </div>
      <Sheet open={!!selected} onClose={() => setSelected(null)} title={selected?.name}>
        {selected && (
          <div class="sheet-body">
            <p class="muted small">PID {selected.pid} · {selected.user}</p>
            <p class="muted small mono break">{selected.command.slice(0, 400)}</p>
            <Button kind="primary" block onClick={() => watch(selected)}>🔔 {t('ps.watch')}</Button>
            <Button block onClick={() => kill(selected, false)}>{t('ps.end')}</Button>
            <Button kind="danger" block onClick={() => kill(selected, true)}>{t('ps.kill')}</Button>
          </div>
        )}
      </Sheet>
    </div>
  )
}

interface Ran { cmd: string; out: string; code: number; ms: number }
// Kept while the panel is open, so leaving the page does not lose it.
let ran: Ran[] = []

export function ExecPage({ nav }: { nav: Nav }) {
  const [cmd, setCmd] = useState('')
  const [history, setHistory] = useState(ran)
  const run = async () => {
    const c = cmd.trim()
    if (!c) return
    try {
      const r = await post<{ output: string; exit_code: number; duration: number; timed_out: boolean }>('exec', { command: c })
      ran = [{ cmd: c, out: r.output + (r.timed_out ? '\n[timeout]' : ''), code: r.exit_code, ms: Math.round(r.duration / 1e6) }, ...ran].slice(0, 20)
      setHistory(ran)
      setCmd('')
    } catch (e) {
      const m = errorText(e)
      if (m) toast(m, 'err')
    }
  }
  const background = async () => {
    try {
      await post('tasks', { kind: 'shell', command: cmd.trim(), notify: true })
      setCmd('')
      nav.push('tasks')
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }
  return (
    <div class="page">
      <div class="inline-form">
        <Field value={cmd} onInput={setCmd} placeholder="ls -la ~" mono onEnter={run} />
        <Button kind="primary" onClick={run}>▶</Button>
      </div>
      {cmd.trim() && <Button block onClick={background}>⏱ {t('exec.background')}</Button>}
      {history.length === 0 && <p class="muted small">{t('exec.hint')}</p>}
      {history.map(h => (
        <Card title={<button type="button" class="link mono" title={t('exec.again')} onClick={() => { setCmd(h.cmd); window.scrollTo(0, 0) }}>$ {h.cmd}</button>} right={<span class={h.code === 0 ? 'ok-text' : 'err-text'}>{h.code} · {h.ms}ms</span>}>
          <pre class="output">{h.out || t('exec.no_output')}</pre>
        </Card>
      ))}
    </div>
  )
}

export function NotifyPage() {
  const [text, setText] = useState('')
  const [url, setUrl] = useState('')
  const [clip, setClip] = useState<{ text?: string; image?: string; empty: boolean } | null>(null)
  const [clipText, setClipText] = useState('')
  return (
    <div class="page">
      <Card title={`💬 ${t('notify.title')}`}>
        <div class="inline-form">
          <Field value={text} onInput={setText} placeholder={t('notify.placeholder')} onEnter={() => document.getElementById('notify-send')?.click()} />
          <Button kind="primary" onClick={async () => {
            if (!text.trim()) return
            try { await post('notify', { body: text }); setText(''); toast(t('notify.sent'), 'ok') } catch (e) { toast(errorText(e), 'err') }
          }}><span id="notify-send">➤</span></Button>
        </div>
      </Card>
      <Card title={`🌐 ${t('open.title')}`}>
        <div class="inline-form">
          <Field value={url} onInput={setUrl} placeholder="https://" inputMode="url" />
          <Button kind="primary" onClick={async () => {
            try { await post('open', { url }); setUrl(''); toast(t('open.done'), 'ok') } catch (e) { toast(errorText(e), 'err') }
          }}>↗</Button>
        </div>
      </Card>
      <Card title={`📋 ${t('clip.title')}`}>
        <div class="inline-form">
          <label class="field"><textarea rows={2} value={clipText} placeholder={t('clip.placeholder')} onInput={e => setClipText((e.target as HTMLTextAreaElement).value)} /></label>
          <Button kind="primary" onClick={async () => {
            try { await post('clipboard', { text: clipText }); setClipText(''); toast(t('clip.set'), 'ok') } catch (e) { toast(errorText(e), 'err') }
          }}>⤵</Button>
        </div>
        <Button block onClick={async () => {
          try { setClip(await get('clipboard')) } catch (e) { const m = errorText(e); if (m) toast(m, 'err') }
        }}>{t('clip.read')}</Button>
        {clip && (clip.empty ? <p class="muted">{t('clip.empty')}</p> : clip.image ? <img class="shot" src={clip.image} alt="" /> : (
          <>
            <pre class="output">{clip.text}</pre>
            <Button small onClick={async () => {
              try { await navigator.clipboard.writeText(clip.text ?? ''); toast(t('clip.copied'), 'ok') } catch { toast(t('clip.copy_failed'), 'err') }
            }}>{t('clip.copy')}</Button>
          </>
        ))}
      </Card>
    </div>
  )
}

export function ConfirmRow(props: { title: string; hint?: string; icon: string; danger?: boolean; question: string; onConfirm: () => Promise<void> }) {
  return <Row icon={props.icon} title={props.title} hint={props.hint} danger={props.danger} onClick={async () => { if (await confirmDialog(props.question)) await props.onConfirm() }} />
}
