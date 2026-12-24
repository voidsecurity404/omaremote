import { useEffect, useState } from 'preact/hooks'
import { blob, del, errorText, get, post } from '../api'
import { Button, Card, ErrorBox, Meter, Slider, Spinner, Tile } from '../components/ui'
import { bytes, clock, duration, rate } from '../format'
import { t } from '../i18n'
import { meStore, poll, toast, useStore } from '../state'
import { confirmDialog, haptic } from '../telegram'
import { MacroTiles } from './Macros'
import type { SystemInfo, TaskList } from '../types'
import type { Nav } from '../app'

export function Dashboard({ nav }: { nav: Nav }) {
  const me = useStore(meStore)
  const [info, setInfo] = useState<SystemInfo | null>(null)
  const [error, setError] = useState('')
  const [shot, setShot] = useState<string | null>(null)

  const [running, setRunning] = useState<string[]>([])
  useEffect(() => poll(() => {
    get<TaskList>('tasks').then(d => setRunning(d.runs.filter(r => r.state === 'running').map(r => r.name))).catch(() => {})
  }, 6000), [])

  const load = async () => {
    try {
      setInfo(await get<SystemInfo>('system'))
      setError('')
    } catch (e) {
      setError(errorText(e))
    }
  }
  useEffect(() => poll(load, 3000), [])
  useEffect(() => () => { if (shot) URL.revokeObjectURL(shot) }, [shot])

  const screenshot = async () => {
    try {
      const b = await blob('screenshot?format=jpeg&quality=80')
      if (shot) URL.revokeObjectURL(shot)
      setShot(URL.createObjectURL(b))
      haptic.ok()
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }

  const lock = async () => {
    try {
      await post('power', { action: 'lock' })
      toast(t('power.locked'), 'ok')
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }

  const cancelPending = async () => {
    try {
      await del('power')
      toast(t('power.cancelled'), 'ok')
    } catch (e) {
      toast(errorText(e), 'err')
    }
    void load()
  }

  if (!info && !error) return <Spinner label={t('loading')} />
  const cpuTemp = info?.temps?.find(x => x.label === 'CPU')
  const rootDisk = info?.disks?.find(d => d.mount === '/') ?? info?.disks?.[0]

  return (
    <div class="page">
      {error && <ErrorBox error={error} onRetry={load} />}
      {me && !me.second_factor && (
        <button type="button" class="banner warn" onClick={() => nav.push('security')}>
          <span>🔐</span>
          <span>{t('dash.no_factor')}</span>
          <span class="chev">›</span>
        </button>
      )}
      {running.length > 0 && (
        <button type="button" class="banner info" onClick={() => nav.push('tasks')}>
          <span>⏳</span>
          <span>{t('dash.running', running.join(', '))}</span>
          <span class="chev">›</span>
        </button>
      )}
      {info?.pending_power && (
        <div class="banner info">
          <span>⏰</span>
          <span>{t('dash.pending', t('power.' + info.pending_power.action), clock(info.pending_power.at))}</span>
          <Button small onClick={async () => {
            if (await confirmDialog(t('power.cancel_q'))) await cancelPending()
          }}>{t('cancel')}</Button>
        </div>
      )}
      {info && (
        <>
          <div class="hero">
            <div class="hero-title">
              <span class="dot ok" />
              <h1>{info.hostname}</h1>
            </div>
            <div class="hero-sub">{info.os} · {t('dash.uptime')} {duration(info.uptime)} · {t('dash.load')} {info.load[0].toFixed(2)}</div>
            {info.active_window && <div class="hero-sub">🪟 {info.active_window.class} — {info.active_window.title}</div>}
          </div>

          <div class="tiles">
            <Tile icon="📸" label={t('tile.screenshot')} onClick={screenshot} />
            <Tile icon="🖥" label={t('tile.terminal')} onClick={() => nav.tab('terminal')} />
            <Tile icon="📁" label={t('tile.files')} onClick={() => nav.tab('files')} />
            <Tile icon="🔒" label={t('tile.lock')} onClick={lock} />
            <Tile icon="⚡" label={t('tile.power')} onClick={() => nav.push('power')} />
            <Tile icon="📺" label={t('tile.live')} onClick={() => nav.tab('screen')} />
            <Tile icon="🤖" label={t('tab.claude')} onClick={() => nav.tab('claude')} />
            <Tile icon="⏱" label={t('page.tasks')} onClick={() => nav.push('tasks')} />
            <Tile icon="🩺" label={t('page.health')} onClick={() => nav.push('health')} />
          </div>

          {shot && (
            <Card title={t('tile.screenshot')} right={<Button small kind="ghost" onClick={() => setShot(null)}>✕</Button>} pad={false}>
              <img class="shot" src={shot} alt="" onClick={() => nav.tab('screen')} />
            </Card>
          )}

          <MacroTiles onAll={() => nav.push('macros')} />

          <Card title={t('dash.system')} right={<Button small kind="ghost" onClick={() => nav.push('history')}>📈 {t('page.history')}</Button>}>
            <Meter label={`CPU${cpuTemp ? ` · ${Math.round(cpuTemp.celsius)}°C` : ''}`} value={info.cpu.percent} detail={`${info.cpu.cores} × ${info.cpu.freq_mhz ? (info.cpu.freq_mhz / 1000).toFixed(1) + ' GHz' : ''} ${info.cpu.model}`} warn={70} danger={90} />
            <Meter label="RAM" value={info.memory.percent} detail={`${bytes(info.memory.used)} / ${bytes(info.memory.total)}${info.memory.swap_used ? ` · swap ${bytes(info.memory.swap_used)}` : ''}`} warn={75} danger={90} />
            {rootDisk && <Meter label={`${t('dash.disk')} ${rootDisk.mount}`} value={rootDisk.percent} detail={`${bytes(rootDisk.used)} / ${bytes(rootDisk.total)} · ${t('dash.free')} ${bytes(rootDisk.free)}`} warn={85} danger={95} />}
            {info.gpu?.map(g => <Meter label={`GPU ${g.name}`} value={g.percent} />)}
          </Card>

          <Card title={t('dash.controls')}>
            {info.volume.available && (
              <Slider icon={info.volume.muted ? '🔇' : '🔊'} value={info.volume.percent} max={150} onCommit={async v => {
                try { await post('media', { action: 'volume', value: v }); void load() } catch (e) { toast(errorText(e), 'err') }
              }} />
            )}
            {info.brightness.available && (
              <Slider icon="☀️" value={info.brightness.percent} min={1} onCommit={async v => {
                try { await post('media', { action: 'brightness', value: v }); void load() } catch (e) { toast(errorText(e), 'err') }
              }} />
            )}
          </Card>

          <Card title={t('dash.details')}>
            <div class="stats">
              {info.battery && (
                <div class="stat">
                  <span class="stat-k">{info.battery.plugged ? '🔌' : '🔋'} {t('dash.battery')}</span>
                  <span class="stat-v">{info.battery.percent}% <small>{info.battery.status}{info.battery.time_left ? ` · ${info.battery.time_left}` : ''}</small></span>
                </div>
              )}
              <div class="stat">
                <span class="stat-k">🌐 {t('dash.network')}</span>
                <span class="stat-v">↓ {rate(info.network.rx_rate)} · ↑ {rate(info.network.tx_rate)}</span>
              </div>
              {info.network.interfaces?.map(i => (
                <div class="stat"><span class="stat-k">{i.name}</span><span class="stat-v mono">{i.addrs.join(', ')}</span></div>
              ))}
              {info.temps?.map(x => (
                <div class="stat"><span class="stat-k">🌡 {x.label}</span><span class="stat-v">{Math.round(x.celsius)}°C</span></div>
              ))}
              {info.disks?.filter(d => d !== rootDisk).map(d => (
                <div class="stat"><span class="stat-k">🗄 {d.mount}</span><span class="stat-v">{bytes(d.used)} / {bytes(d.total)} ({Math.round(d.percent)}%)</span></div>
              ))}
              <div class="stat"><span class="stat-k">🐧 {t('sys.kernel')}</span><span class="stat-v mono">{info.kernel}</span></div>
            </div>
          </Card>
        </>
      )}
    </div>
  )
}
