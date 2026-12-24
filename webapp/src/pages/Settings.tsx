import { useEffect, useState } from 'preact/hooks'
import { errorText, get, put } from '../api'
import { Button, Card, Empty, ErrorBox, Field, Row, Segmented, Spinner, Toggle } from '../components/ui'
import { dateTime } from '../format'
import { languageNames, setLang, t } from '../i18n'
import { meStore, poll, toast } from '../state'
import { haptic } from '../telegram'
import type { AuditEntry, Settings } from '../types'

export function SettingsPage() {
  const [s, setS] = useState<Settings | null>(null)
  const [saved, setSaved] = useState<string>('')
  const [error, setError] = useState('')

  useEffect(() => {
    get<Settings>('settings').then(v => { setS(v); setSaved(JSON.stringify(v)) }).catch(e => setError(errorText(e)))
  }, [])

  if (error) return <div class="page"><ErrorBox error={error} /></div>
  if (!s) return <Spinner />
  const dirty = JSON.stringify(s) !== saved
  const set = <K extends keyof Settings>(k: K, v: Settings[K]) => setS({ ...s, [k]: v })
  const alert = <K extends keyof Settings['alerts']>(k: K, v: Settings['alerts'][K]) => setS({ ...s, alerts: { ...s.alerts, [k]: v } })
  const privacy = <K extends keyof Settings['privacy']>(k: K, v: Settings['privacy'][K]) => setS({ ...s, privacy: { ...s.privacy, [k]: v } })
  const num = (v: string, lo: number, hi: number) => Math.max(lo, Math.min(hi, Math.round(Number(v) || 0)))

  const save = async () => {
    try {
      const v = await put<Settings>('settings', s)
      setS(v)
      setSaved(JSON.stringify(v))
      setLang(v.language)
      const me = meStore.get()
      if (me) meStore.set({ ...me, language: v.language, elevation_minutes: v.elevation_minutes })
      haptic.ok()
      toast(t('saved'), 'ok')
    } catch (e) {
      const m = errorText(e)
      if (m) toast(m, 'err')
    }
  }

  return (
    <div class="page">
      <Card title={`🌐 ${t('set.language')}`}>
        <Segmented value={s.language} onChange={v => set('language', v)} options={Object.keys(languageNames).map(l => ({ value: l, label: languageNames[l] }))} />
      </Card>

      <Card title={`🔔 ${t('set.alerts')}`} pad={false}>
        <Toggle label={t('set.a_online')} hint={t('set.a_online_hint')} checked={s.alerts.online} onChange={v => alert('online', v)} />
        <Toggle label={t('set.a_power')} hint={t('set.a_power_hint')} checked={s.alerts.power} onChange={v => alert('power', v)} />
        <Toggle label={t('set.a_unauth')} hint={t('set.a_unauth_hint')} checked={s.alerts.unauthorized} onChange={v => alert('unauthorized', v)} />
        <Toggle label={t('set.a_battery')} checked={s.alerts.battery} onChange={v => alert('battery', v)} />
        {s.alerts.battery && <div class="row"><span class="row-main"><span class="row-hint">{t('set.threshold')} %</span></span><input class="num" type="number" min={5} max={50} value={s.alerts.battery_threshold} onChange={e => alert('battery_threshold', num((e.target as HTMLInputElement).value, 5, 50))} /></div>}
        <Toggle label={t('set.a_temp')} checked={s.alerts.temperature} onChange={v => alert('temperature', v)} />
        {s.alerts.temperature && <div class="row"><span class="row-main"><span class="row-hint">{t('set.threshold')} °C</span></span><input class="num" type="number" min={60} max={105} value={s.alerts.temperature_threshold} onChange={e => alert('temperature_threshold', num((e.target as HTMLInputElement).value, 60, 105))} /></div>}
        <Toggle label={t('set.a_disk')} checked={s.alerts.disk} onChange={v => alert('disk', v)} />
        {s.alerts.disk && <div class="row"><span class="row-main"><span class="row-hint">{t('set.threshold')} %</span></span><input class="num" type="number" min={50} max={99} value={s.alerts.disk_threshold} onChange={e => alert('disk_threshold', num((e.target as HTMLInputElement).value, 50, 99))} /></div>}
        <Toggle label={t('set.a_notif')} hint={t('set.a_notif_hint')} checked={s.alerts.forward_notifications} onChange={v => alert('forward_notifications', v)} />
      </Card>

      <Card title={`🕵️ ${t('set.privacy')}`} pad={false}>
        <Toggle label={t('set.p_sessions')} hint={t('set.p_sessions_hint')} checked={s.privacy.notify_local_sessions} onChange={v => privacy('notify_local_sessions', v)} />
        <Toggle label={t('set.p_capture')} hint={t('set.p_capture_hint')} checked={s.privacy.notify_local_capture} onChange={v => privacy('notify_local_capture', v)} />
      </Card>

      <Card title={`🛡 ${t('set.security')}`} pad={false}>
        <Toggle label={t('set.chat_controls')} hint={t('set.chat_controls_hint')} checked={s.chat_controls} onChange={v => set('chat_controls', v)} />
        {s.chat_controls && <Toggle label={t('set.chat_shell')} hint={t('set.chat_shell_hint')} checked={s.chat_shell} onChange={v => set('chat_shell', v)} />}
        <div class="row"><span class="row-main"><span class="row-title">{t('set.elevation')}</span><span class="row-hint">{t('set.minutes')}</span></span><input class="num" type="number" min={1} max={120} value={s.elevation_minutes} onChange={e => set('elevation_minutes', num((e.target as HTMLInputElement).value, 1, 120))} /></div>
        <div class="row"><span class="row-main"><span class="row-title">{t('set.timeout')}</span><span class="row-hint">{t('set.seconds')}</span></span><input class="num" type="number" min={5} max={3600} value={s.shell_timeout} onChange={e => set('shell_timeout', num((e.target as HTMLInputElement).value, 5, 3600))} /></div>
      </Card>

      <Card title="🤖 Claude">
        <Toggle label={t('set.claude')} hint={t('set.claude_hint')} checked={s.claude_enabled} onChange={v => set('claude_enabled', v)} />
        {s.claude_enabled && <Field label={t('set.claude_dir')} value={s.claude_dir} onInput={v => set('claude_dir', v)} mono placeholder="~/Work" />}
        {s.claude_enabled && <Toggle label={t('set.claude_notify')} hint={t('set.claude_notify_hint')} checked={s.claude_notify} onChange={v => set('claude_notify', v)} />}
      </Card>

      <Card title={`📁 ${t('set.files')}`}>
        <Field label={t('set.upload_dir')} value={s.upload_dir} onInput={v => set('upload_dir', v)} mono />
        <Toggle label={t('set.show_hidden')} checked={s.show_hidden} onChange={v => set('show_hidden', v)} />
        <div class="row"><span class="row-main"><span class="row-title">{t('set.record')}</span><span class="row-hint">{t('set.seconds')}</span></span><input class="num" type="number" min={5} max={300} value={s.record_seconds} onChange={e => set('record_seconds', num((e.target as HTMLInputElement).value, 5, 300))} /></div>
      </Card>

      <div class={`save-bar ${dirty ? 'show' : ''}`}>
        <Button kind="ghost" onClick={() => setS(JSON.parse(saved))}>{t('reset')}</Button>
        <Button kind="primary" onClick={save}>{t('save')}</Button>
      </div>
    </div>
  )
}

const SOURCES = ['all', 'bot', 'webapp', 'panel', 'system'] as const

export function LogPage() {
  const [list, setList] = useState<AuditEntry[] | null>(null)
  const [source, setSource] = useState<typeof SOURCES[number]>('all')
  const [error, setError] = useState('')
  useEffect(() => poll(() => {
    get<AuditEntry[]>('audit?limit=300').then(l => { setList(l ?? []); setError('') }).catch(e => setError(errorText(e)))
  }, 5000), [])
  if (!list && !error) return <Spinner />
  const shown = (list ?? []).filter(e => source === 'all' || e.source === source)
  return (
    <div class="page">
      <Segmented value={source} onChange={setSource} options={SOURCES.map(s => ({ value: s, label: t('log.' + s) }))} />
      {error && <ErrorBox error={error} />}
      {shown.length === 0 ? <Empty icon="📜">{t('log.empty')}</Empty> : (
        <div class="log">
          {shown.map(e => (
            <div class={`log-row ${e.ok ? '' : 'fail'}`}>
              <span class="log-time">{dateTime(e.time)}</span>
              <span class={`log-src src-${e.source}`}>{e.source}</span>
              <span class="log-action">{e.ok ? '' : '⚠️ '}{e.action}{e.detail ? <small> {e.detail}</small> : null}</span>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

export function AboutRows() {
  const me = meStore.get()
  return (
    <>
      <Row icon="💻" title={me?.hostname ?? '—'} hint={`Omaremote ${me?.version ?? ''}`} />
    </>
  )
}
