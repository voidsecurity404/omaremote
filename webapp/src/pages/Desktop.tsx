import { useEffect, useState } from 'preact/hooks'
import { errorText, get, post } from '../api'
import { Button, Card, Empty, ErrorBox, Field, Segmented, Slider, Spinner, Toggle } from '../components/ui'
import { t } from '../i18n'
import { poll, toast } from '../state'
import { confirmDialog, haptic } from '../telegram'
import type { MediaState, OmarchyState, WindowsState } from '../types'

export function MediaPage() {
  const [m, setM] = useState<MediaState | null>(null)
  const [error, setError] = useState('')
  const load = async () => {
    try { setM(await get<MediaState>('media')); setError('') } catch (e) { setError(errorText(e)) }
  }
  useEffect(() => poll(load, 4000), [])
  const act = async (body: Record<string, unknown>) => {
    try { setM(await post<MediaState>('media', body)); haptic.tap() } catch (e) { toast(errorText(e), 'err') }
  }
  if (!m && !error) return <Spinner label={t('loading')} />
  return (
    <div class="page">
      {error && <ErrorBox error={error} onRetry={load} />}
      {m && (
        <>
          <Card title={`🔊 ${t('media.sound')}`} right={m.volume.available && <Button small onClick={() => act({ action: 'mute' })}>{m.volume.muted ? '🔇' : '🔈'}</Button>}>
            {m.volume.available ? <Slider icon="🔊" value={m.volume.percent} max={150} onCommit={v => act({ action: 'volume', value: v })} /> : <p class="muted">{t('media.no_audio')}</p>}
            {m.brightness.available && <Slider icon="☀️" value={m.brightness.percent} min={1} onCommit={v => act({ action: 'brightness', value: v })} />}
          </Card>
          {m.players.length === 0 ? <Empty icon="🎵">{t('media.no_player')}</Empty> : m.players.map(p => (
            <Card title={`${p.status === 'Playing' ? '▶️' : '⏸'} ${p.name}`}>
              <div class="player">
                <div class="player-title">{p.title || '—'}</div>
                <div class="muted">{[p.artist, p.album].filter(Boolean).join(' · ')}</div>
                <div class="row-buttons center">
                  <Button disabled={!p.can_prev} onClick={() => act({ action: 'previous', bus: p.bus })}>⏮</Button>
                  <Button kind="primary" onClick={() => act({ action: 'play-pause', bus: p.bus })}>{p.status === 'Playing' ? '⏸' : '▶'}</Button>
                  <Button disabled={!p.can_next} onClick={() => act({ action: 'next', bus: p.bus })}>⏭</Button>
                </div>
              </div>
            </Card>
          ))}
        </>
      )}
    </div>
  )
}

export function WindowsPage() {
  const [w, setW] = useState<WindowsState | null>(null)
  const [error, setError] = useState('')
  const [app, setApp] = useState('')
  const load = async () => {
    try { setW(await get<WindowsState>('windows')); setError('') } catch (e) { setError(errorText(e)) }
  }
  useEffect(() => poll(load, 4000), [])
  const act = async (body: Record<string, unknown>) => {
    try { setW(await post<WindowsState>('windows', body)); haptic.tap() } catch (e) { const m = errorText(e); if (m) toast(m, 'err') }
  }
  const launch = async () => {
    if (!app.trim()) return
    try { await post('launch', { command: app }); toast(t('win.launched'), 'ok'); setApp(''); setTimeout(load, 1200) } catch (e) { const m = errorText(e); if (m) toast(m, 'err') }
  }
  if (!w && !error) return <Spinner label={t('loading')} />
  return (
    <div class="page">
      {error && <ErrorBox error={error} onRetry={load} />}
      <Card title={`🚀 ${t('win.launch')}`}>
        <div class="inline-form">
          <Field value={app} onInput={setApp} placeholder="firefox, nautilus, alacritty…" onEnter={launch} />
          <Button kind="primary" onClick={launch}>▶</Button>
        </div>
      </Card>
      {w && (
        <>
          <div class="ws-grid">
            {w.workspaces.map(ws => (
              <button type="button" class={`ws ${w.monitors.some(m => (m as unknown as { activeWorkspace?: { id: number } }).activeWorkspace?.id === ws.id) ? 'active' : ''}`} onClick={() => act({ action: 'workspace', workspace: ws.id })}>
                <b>{ws.id}</b><small>{ws.windows}</small>
              </button>
            ))}
          </div>
          {w.clients.length === 0 ? <Empty icon="🪟">{t('win.none')}</Empty> : (
            <div class="list">
              {w.clients.map(c => (
                <div class={`win ${c.address === w.active ? 'active' : ''}`}>
                  <button type="button" class="win-main" onClick={() => act({ action: 'focus', address: c.address })}>
                    <span class="win-class">{c.class || '?'} <small>· ws {c.workspace.id}{c.floating ? ' · float' : ''}</small></span>
                    <span class="win-title">{c.title}</span>
                  </button>
                  <Button small kind="ghost" onClick={async () => { if (await confirmDialog(t('win.close_q', c.class))) await act({ action: 'close', address: c.address }) }}>✕</Button>
                </div>
              ))}
            </div>
          )}
        </>
      )}
    </div>
  )
}

export function OmarchyPage() {
  const [s, setS] = useState<OmarchyState | null>(null)
  const [error, setError] = useState('')
  const [busyTheme, setBusyTheme] = useState('')
  const load = async () => {
    try { setS(await get<OmarchyState>('omarchy')); setError('') } catch (e) { setError(errorText(e)) }
  }
  useEffect(() => { void load() }, [])
  const act = async (body: Record<string, unknown>) => {
    try { setS(await post<OmarchyState>('omarchy', body)); haptic.ok() } catch (e) {
      toast(errorText(e), 'err')
      void load() // put a flipped switch back to what is true
    }
  }
  if (!s && !error) return <Spinner label={t('loading')} />
  if (s && !s.available) return <Empty icon="🎨">{t('om.none')}</Empty>
  return (
    <div class="page">
      {error && <ErrorBox error={error} onRetry={load} />}
      {s && (
        <>
          <Card title={`🎛 ${t('om.toggles')}`} pad={false}>
            <Toggle label={`🌙 ${t('om.nightlight')}`} checked={s.nightlight} onChange={v => act({ action: 'toggle', name: 'nightlight', on: v })} />
            <Toggle label={`☕ ${t('om.awake')}`} hint={t('om.awake_hint')} checked={s.stay_awake} onChange={v => act({ action: 'toggle', name: 'stay_awake', on: v })} />
            <Toggle label={`🔕 ${t('om.dnd')}`} checked={s.silenced} onChange={v => act({ action: 'toggle', name: 'silence', on: v })} />
          </Card>
          {s.power_profiles && s.power_profiles.length > 0 && (
            <Card title={`⚡ ${t('om.profile')}`}>
              <Segmented value={s.power_profile} onChange={v => act({ action: 'profile', name: v })} options={s.power_profiles.map(p => ({ value: p, label: p }))} />
            </Card>
          )}
          <Card title={`🎨 ${t('om.theme')}: ${s.theme}`} right={<Button small onClick={() => act({ action: 'background' })}>🖼 {t('om.next_bg')}</Button>}>
            <div class="theme-grid">
              {(s.themes ?? []).map(th => (
                <button type="button" class={`theme ${th === s.theme ? 'active' : ''}`} disabled={!!busyTheme} onClick={async () => {
                  setBusyTheme(th)
                  try { await act({ action: 'theme', name: th }) } finally { setBusyTheme('') }
                }}>
                  {busyTheme === th ? <span class="spinner" /> : null}{th}
                </button>
              ))}
            </div>
          </Card>
        </>
      )}
    </div>
  )
}
