import { useEffect, useState } from 'preact/hooks'
import { del, errorText, get, post } from '../api'
import { PinPad } from '../components/Elevate'
import { Badge, Button, Card, Row, Sheet, Spinner } from '../components/ui'
import { dateTime } from '../format'
import { t } from '../i18n'
import { meStore, toast, useStore, type Me } from '../state'
import { confirmDialog, haptic, initBiometric, popup } from '../telegram'
import type { SessionInfo } from '../types'

/** "Android · Telegram" from a raw User-Agent. */
function device(ua: string): string {
  if (!ua) return 'Telegram'
  const os = /iPhone|iPad/.test(ua) ? 'iOS' : /Android/.test(ua) ? 'Android' : /Mac OS X/.test(ua) ? 'macOS' : /Windows/.test(ua) ? 'Windows' : /Linux/.test(ua) ? 'Linux' : ''
  const app = /Telegram/i.test(ua) ? 'Telegram' : /HeadlessChrome/.test(ua) ? 'Headless Chrome' : /Edg\//.test(ua) ? 'Edge' : /Firefox\//.test(ua) ? 'Firefox' : /Chrome\//.test(ua) ? 'Chrome' : /Safari\//.test(ua) ? 'Safari' : 'WebView'
  return os ? `${os} · ${app}` : app
}

export function SecurityPage() {
  const me = useStore(meStore)
  const [sessions, setSessions] = useState<SessionInfo[] | null>(null)
  const [pinStep, setPinStep] = useState<'' | 'new' | 'confirm'>('')
  const [firstPin, setFirstPin] = useState('')
  const [pinError, setPinError] = useState('')
  const [bioAvailable, setBioAvailable] = useState<boolean | null>(null)
  const [bioType, setBioType] = useState('')

  const loadSessions = () => get<SessionInfo[]>('sessions').then(setSessions).catch(e => toast(errorText(e), 'err'))
  const refreshMe = async () => {
    const m = await get<Me>('me')
    const cur = meStore.get()
    meStore.set({ ...cur, ...m, token: cur?.token, user: cur?.user })
  }

  useEffect(() => {
    void loadSessions()
    void initBiometric().then(bm => {
      setBioAvailable(!!bm && bm.isBiometricAvailable)
      setBioType(bm?.biometricType ?? '')
    })
  }, [])

  const savePin = async (pin: string) => {
    if (pinStep === 'new') {
      setFirstPin(pin)
      setPinError('')
      setPinStep('confirm')
      return
    }
    if (pin !== firstPin) {
      haptic.err()
      setPinError(t('sec.pin_mismatch'))
      setPinStep('new')
      setFirstPin('')
      return
    }
    try {
      const m = await post<Me>('pin', { pin })
      const cur = meStore.get()
      meStore.set({ ...cur, ...m, token: cur?.token, user: cur?.user })
      haptic.ok()
      toast(t('sec.pin_saved'), 'ok')
      setPinStep('')
      setFirstPin('')
    } catch (e) {
      const msg = errorText(e)
      setPinError(msg)
      setPinStep('new')
    }
  }

  const removePin = async () => {
    if (!(await confirmDialog(t('sec.pin_remove_q')))) return
    try {
      await del('pin')
      await refreshMe()
      toast(t('sec.pin_removed'), 'ok')
    } catch (e) {
      const msg = errorText(e)
      if (msg) toast(msg, 'err')
    }
  }

  const registerBiometric = async () => {
    const bm = await initBiometric()
    if (!bm || !bm.isBiometricAvailable) {
      toast(t('sec.bio_unavailable'), 'err')
      return
    }
    if (!bm.isAccessGranted) {
      const granted = await new Promise<boolean>(r => bm.requestAccess({ reason: t('bio.reason') }, r))
      if (!granted) {
        toast(t('sec.bio_denied'), 'err')
        if (bm.isAccessRequested) bm.openSettings()
        return
      }
    }
    try {
      const r = await post<{ secret: string }>('biometric/register')
      const ok = await new Promise<boolean>(res => bm.updateBiometricToken(r.secret, res))
      if (!ok) throw new Error(t('sec.bio_store_failed'))
      await refreshMe()
      haptic.ok()
      toast(t('sec.bio_saved'), 'ok')
    } catch (e) {
      const msg = errorText(e)
      if (msg) toast(msg, 'err')
    }
  }

  const removeBiometric = async () => {
    if (!(await confirmDialog(t('sec.bio_remove_q')))) return
    try {
      await del('biometric')
      const bm = await initBiometric()
      if (bm?.isBiometricTokenSaved) bm.updateBiometricToken('')
      await refreshMe()
      toast(t('sec.bio_removed'), 'ok')
    } catch (e) {
      const msg = errorText(e)
      if (msg) toast(msg, 'err')
    }
  }

  const revoke = async (s: SessionInfo) => {
    if (!(await confirmDialog(t('sec.revoke_q')))) return
    try {
      await del(`sessions/${s.id}`)
      if (s.current) location.reload()
      else void loadSessions()
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }

  const revokeAll = async () => {
    if (!(await confirmDialog(t('sec.revoke_all_q')))) return
    try {
      await del('sessions/all')
      location.reload()
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }

  const panic = async () => {
    const id = await popup(`🚨 ${t('panic.title')}`, t('panic.text'), [
      { id: 'go', type: 'destructive', text: t('panic.button') },
      { id: '', type: 'cancel' },
    ])
    if (id !== 'go') return
    try {
      await post('panic')
      haptic.warn()
      toast(t('panic.done'), 'ok')
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }

  if (!me) return <Spinner />
  const bioName = bioType === 'face' ? 'Face ID' : bioType === 'finger' ? t('sec.fingerprint') : t('sec.biometrics')

  return (
    <div class="page">
      {!me.second_factor && <div class="banner warn"><span>⚠️</span><span>{t('sec.none_warning')}</span></div>}
      <Card title={`🔐 ${t('sec.factors')}`} pad={false}>
        <Row icon="🔢" title="PIN" hint={t('sec.pin_hint')} right={me.pin_set ? <Badge kind="ok">{t('on')}</Badge> : <Badge>{t('off')}</Badge>} />
        <div class="card-actions">
          <Button small kind={me.pin_set ? 'secondary' : 'primary'} onClick={() => { setPinError(''); setPinStep('new') }}>{me.pin_set ? t('sec.pin_change') : t('sec.pin_set')}</Button>
          {me.pin_set && me.biometric_set && <Button small kind="danger" onClick={removePin}>{t('delete')}</Button>}
        </div>
        <Row icon={bioType === 'face' ? '🙂' : '👆'} title={bioName} hint={bioAvailable === false ? t('sec.bio_unavailable') : t('sec.bio_hint')} right={me.biometric_set ? <Badge kind="ok">{t('on')}</Badge> : <Badge>{t('off')}</Badge>} />
        <div class="card-actions">
          <Button small kind={me.biometric_set ? 'secondary' : 'primary'} disabled={bioAvailable === false} onClick={registerBiometric}>{me.biometric_set ? t('sec.bio_reset') : t('sec.bio_set')}</Button>
          {me.biometric_set && me.pin_set && <Button small kind="danger" onClick={removeBiometric}>{t('delete')}</Button>}
        </div>
        {me.second_factor && (
          <Row icon="⏱" title={t('sec.elevation')} hint={me.elevated && me.elevated_until ? t('sec.elevated_until', dateTime(me.elevated_until)) : t('sec.not_elevated')} />
        )}
      </Card>

      <Card title={`📱 ${t('sec.sessions')}`} right={<Button small kind="ghost" onClick={revokeAll}>{t('sec.revoke_all')}</Button>} pad={false}>
        {sessions === null ? <Spinner /> : sessions.map(s => (
          <Row
            icon={s.current ? '📍' : '📱'}
            title={<>{device(s.agent)} {s.current && <Badge kind="ok">{t('sec.this')}</Badge>} {s.elevated && <Badge kind="warn">🔓</Badge>}</>}
            hint={`${s.ip} · ${t('sec.last_seen')} ${dateTime(s.last_seen)}`}
            right={<Button small kind="ghost" onClick={() => revoke(s)}>✕</Button>}
          />
        ))}
      </Card>

      <Card title={`🚨 ${t('panic.title')}`}>
        <p class="muted small">{t('panic.text')}</p>
        <Button kind="danger" block onClick={panic}>{t('panic.button')}</Button>
      </Card>

      <Sheet open={pinStep !== ''} onClose={() => { setPinStep(''); setFirstPin('') }} title={pinStep === 'confirm' ? t('sec.pin_confirm') : t('sec.pin_new')}>
        <PinPad key={pinStep} onSubmit={savePin} error={pinError} label={t('sec.pin_rules')} />
      </Sheet>
    </div>
  )
}
