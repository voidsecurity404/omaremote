import { useEffect, useState } from 'preact/hooks'
import { ApiError, errorText, get, post } from '../api'
import { t } from '../i18n'
import { meStore, useStore, type Me } from '../state'
import { haptic, initBiometric } from '../telegram'
import { PinPad } from './Elevate'
import { Button } from './ui'

// The panel opens locked: nothing else is shown (and the server answers
// nothing else) until the PIN or Face ID is given. Without any lock yet, the
// first screen creates the PIN.

function applyMe(m: Me) {
  const cur = meStore.get()
  meStore.set({ ...cur, ...m, token: cur?.token, user: cur?.user })
}

function lockError(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.code === 'wrong_pin') return t('lock.wrong_pin')
    if (e.code === 'wrong_biometric') return t('lock.wrong_biometric')
    if (e.code === 'locked' && e.status === 429) return t('lock.too_many', e.message.match(/\d\d:\d\d/)?.[0] ?? '')
  }
  return errorText(e)
}

/** Face ID / fingerprint key stored by Telegram on this phone, or ''. */
async function biometricToken(): Promise<string> {
  const bm = await initBiometric()
  if (!bm || !bm.isBiometricAvailable || !bm.isBiometricTokenSaved) return ''
  if (!bm.isAccessGranted) {
    const granted = await new Promise<boolean>(r => bm.requestAccess({ reason: t('bio.reason') }, r))
    if (!granted) return ''
  }
  return new Promise<string>(r => bm.authenticate({ reason: t('lock.bio_reason') }, (ok, tok) => r(ok && tok ? tok : '')))
}

function LockHead(props: { title: string; text?: string }) {
  const me = useStore(meStore)
  return (
    <div class="lock-head">
      <div class="lock-icon">🔐</div>
      <h1>{props.title}</h1>
      <p class="muted">{props.text ?? me?.hostname}</p>
    </div>
  )
}

export function LockScreen() {
  const me = useStore(meStore)!
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [bio, setBio] = useState(false)

  const submit = async (body: { pin?: string; biometric?: string }) => {
    setBusy(true)
    setError('')
    try {
      applyMe(await post<Me>('elevate', body))
      haptic.ok()
    } catch (e) {
      haptic.err()
      setError(lockError(e))
    } finally {
      setBusy(false)
    }
  }

  const unlockWithBiometric = async () => {
    const tok = await biometricToken()
    if (tok) await submit({ biometric: tok })
  }

  useEffect(() => {
    void initBiometric().then(bm => {
      const usable = me.biometric_set && !!bm && bm.isBiometricAvailable && bm.isBiometricTokenSaved
      setBio(usable)
      if (usable) void unlockWithBiometric()
    })
  }, [])

  return (
    <div class="lock-screen">
      <LockHead title="Omaremote" text={`${me.hostname} · ${t('lock.subtitle')}`} />
      {bio && (
        <Button kind="primary" block onClick={unlockWithBiometric} disabled={busy}>
          {t('lock.biometric')}
        </Button>
      )}
      {me.pin_set ? (
        <PinPad onSubmit={pin => submit({ pin })} busy={busy} error={error} label={t('lock.pin')} />
      ) : (
        <>
          {error && <div class="pin-error center">{error}</div>}
          {!bio && <p class="muted center">{t('lock.no_method')}</p>}
        </>
      )}
    </div>
  )
}

export function SetupScreen() {
  const [first, setFirst] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  // After the PIN is saved: offer Face ID before showing the panel.
  const [saved, setSaved] = useState<Me | null>(null)

  const onPin = async (pin: string) => {
    if (!first) {
      setFirst(pin)
      setError('')
      return
    }
    if (pin !== first) {
      setFirst('')
      setError(t('setup.mismatch'))
      haptic.err()
      return
    }
    setBusy(true)
    try {
      const m = await post<Me>('pin', { pin })
      haptic.ok()
      const bm = await initBiometric()
      if (bm?.isBiometricAvailable) setSaved(m)
      else applyMe(m)
    } catch (e) {
      setFirst('')
      setError(lockError(e))
      haptic.err()
    } finally {
      setBusy(false)
    }
  }

  const enableBiometric = async () => {
    setBusy(true)
    try {
      const bm = await initBiometric()
      if (bm && !bm.isAccessGranted) {
        const granted = await new Promise<boolean>(r => bm.requestAccess({ reason: t('bio.reason') }, r))
        if (!granted) throw new Error(t('sec.bio_denied'))
      }
      const r = await post<{ secret: string }>('biometric/register')
      const ok = await new Promise<boolean>(res => bm!.updateBiometricToken(r.secret, res))
      if (!ok) throw new Error(t('sec.bio_store_failed'))
      haptic.ok()
      applyMe(await get<Me>('me'))
    } catch (e) {
      setError(errorText(e))
      haptic.err()
      setBusy(false)
    }
  }

  if (saved) {
    return (
      <div class="lock-screen">
        <LockHead title={t('setup.bio_title')} text={t('setup.bio_text')} />
        {error && <div class="pin-error center">{error}</div>}
        <Button kind="primary" block onClick={enableBiometric} disabled={busy}>{t('setup.bio_on')}</Button>
        <Button kind="ghost" block onClick={() => applyMe(saved)} disabled={busy}>{t('setup.later')}</Button>
      </div>
    )
  }

  return (
    <div class="lock-screen">
      <LockHead title={t('setup.title')} text={t('setup.text')} />
      <PinPad key={first ? 'repeat' : 'enter'} onSubmit={onPin} busy={busy} error={error} label={first ? t('setup.repeat') : t('setup.enter')} />
    </div>
  )
}
