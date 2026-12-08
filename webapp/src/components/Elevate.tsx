import { useEffect, useRef, useState } from 'preact/hooks'
import { errorText, post, setElevator } from '../api'
import { t } from '../i18n'
import { meStore, toast, useStore, type Me } from '../state'
import { haptic, initBiometric } from '../telegram'
import { Button, Sheet } from './ui'

export function PinPad(props: { onSubmit: (pin: string) => void | Promise<void>; busy?: boolean; error?: string; label?: string }) {
  const [pin, setPin] = useState('')
  const press = (d: string) => {
    haptic.tap()
    if (d === '⌫') setPin(p => p.slice(0, -1))
    else if (d === '✓') {
      if (pin.length >= 4) {
        void props.onSubmit(pin)
        setPin('')
      }
    } else if (pin.length < 12) setPin(p => p + d)
  }
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (/^[0-9]$/.test(e.key)) press(e.key)
      else if (e.key === 'Backspace') press('⌫')
      else if (e.key === 'Enter') press('✓')
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })
  return (
    <div class="pinpad">
      {props.label && <div class="pin-label">{props.label}</div>}
      <div class={`pin-dots ${props.error ? 'shake' : ''}`}>
        {Array.from({ length: Math.max(4, pin.length) }).map((_, i) => <span class={i < pin.length ? 'on' : ''} />)}
      </div>
      {props.error && <div class="pin-error">{props.error}</div>}
      <div class="pin-keys">
        {['1', '2', '3', '4', '5', '6', '7', '8', '9', '⌫', '0', '✓'].map(k => (
          <button type="button" class={`pin-key ${k === '✓' ? 'pin-ok' : ''}`} disabled={props.busy || (k === '✓' && pin.length < 4)} onClick={() => press(k)}>
            {k}
          </button>
        ))}
      </div>
    </div>
  )
}

/**
 * The elevation sheet. Dangerous actions call elevate(); this asks for the
 * biometric key (stored on the phone by Telegram) or the PIN.
 */
export function ElevateSheet() {
  const me = useStore(meStore)
  const [open, setOpen] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const resolver = useRef<((ok: boolean) => void) | null>(null)
  const [bioReady, setBioReady] = useState(false)

  const finish = (ok: boolean) => {
    setOpen(false)
    setError('')
    resolver.current?.(ok)
    resolver.current = null
  }

  const applyMe = (m: Me) => {
    const cur = meStore.get()
    meStore.set({ ...cur, ...m, token: cur?.token, user: cur?.user })
  }

  const tryBiometric = async (): Promise<boolean> => {
    const bm = await initBiometric()
    if (!bm || !bm.isBiometricAvailable || !bm.isBiometricTokenSaved) return false
    if (!bm.isAccessGranted) {
      const granted = await new Promise<boolean>(r => bm.requestAccess({ reason: t('bio.reason') }, r))
      if (!granted) return false
    }
    const token = await new Promise<string | undefined>(r => bm.authenticate({ reason: t('bio.reason') }, (ok, tok) => r(ok ? tok : undefined)))
    if (!token) return false
    try {
      setBusy(true)
      applyMe(await post<Me>('elevate', { biometric: token }))
      haptic.ok()
      return true
    } catch (e) {
      setError(errorText(e))
      haptic.err()
      return false
    } finally {
      setBusy(false)
    }
  }

  useEffect(() => {
    setElevator(() => new Promise<boolean>(resolve => {
      resolver.current = resolve
      const m = meStore.get()
      setError('')
      setOpen(true)
      if (m?.biometric_set) {
        void tryBiometric().then(ok => { if (ok) finish(true) })
      }
    }))
    void initBiometric().then(bm => setBioReady(!!bm && bm.isBiometricAvailable && bm.isBiometricTokenSaved))
    return () => setElevator(null)
  }, [])

  const submitPin = async (pin: string) => {
    setBusy(true)
    setError('')
    try {
      applyMe(await post<Me>('elevate', { pin }))
      haptic.ok()
      toast(t('elevate.ok', String(meStore.get()?.elevation_minutes ?? 10)), 'ok')
      finish(true)
    } catch (e) {
      haptic.err()
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Sheet open={open} onClose={() => finish(false)} title={`🔐 ${t('elevate.title')}`}>
      <p class="muted center">{t('elevate.text')}</p>
      {me?.biometric_set && bioReady && (
        <Button kind="primary" block onClick={async () => { if (await tryBiometric()) finish(true) }}>
          {t('elevate.biometric')}
        </Button>
      )}
      {me?.pin_set ? (
        <PinPad onSubmit={submitPin} busy={busy} error={error} label={t('elevate.pin')} />
      ) : (
        <>
          {error && <div class="pin-error center">{error}</div>}
          {!bioReady && <p class="muted center">{t('elevate.no_pin')}</p>}
        </>
      )}
      <Button kind="ghost" block onClick={() => finish(false)}>{t('cancel')}</Button>
    </Sheet>
  )
}
