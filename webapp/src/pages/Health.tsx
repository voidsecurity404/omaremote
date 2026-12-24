import { useEffect, useState } from 'preact/hooks'
import { errorText, get, post } from '../api'
import { Button, Card, ErrorBox, Row, Spinner } from '../components/ui'
import { t } from '../i18n'
import { poll, toast } from '../state'
import { popup } from '../telegram'
import type { Check, UpdateState } from '../types'

const ICON = { ok: '✅', warn: '⚠️', err: '❌' }

export function HealthPage() {
  const [checks, setChecks] = useState<Check[] | null>(null)
  const [up, setUp] = useState<UpdateState | null>(null)
  const [error, setError] = useState('')
  const load = () => get<Check[]>('health').then(c => { setChecks(c); setError('') }).catch(e => setError(errorText(e)))
  const loadUp = () => { get<UpdateState>('update').then(setUp).catch(() => {}) }
  useEffect(() => { void load() }, [])
  // Quick while an update is under way, otherwise rarely.
  useEffect(() => poll(loadUp, up?.state ? 2000 : 60000), [up?.state])

  const update = async () => {
    const go = await popup(t('up.title', up!.latest), t('up.confirm'), [{ id: 'go', type: 'default', text: t('up.go') }, { id: '', type: 'cancel' }])
    if (go !== 'go') return
    try {
      await post('update')
      setUp({ ...up!, state: 'downloading', error: '' })
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }

  return (
    <div class="page">
      <Card title={`⬆️ ${t('up.card')}`}>
        <p>Omaremote {up?.current ?? '…'}</p>
        {up?.state ? (
          <p><span class="spinner" /> {t('up.' + up.state)}</p>
        ) : up?.available ? (
          up.possible
            ? <Button kind="primary" block onClick={update}>{t('up.title', up.latest)}</Button>
            : <p class="muted small">{t('up.manual', up.latest)}</p>
        ) : up && <p class="muted small">{up.check_error ? t('up.unknown') : t('up.latest')}</p>}
        {up?.error && <p class="err-text">{t('up.failed', up.error)}</p>}
      </Card>
      {error && <ErrorBox error={error} onRetry={load} />}
      {!checks ? !error && <Spinner label={t('health.checking')} /> : (
        <Card title={`🩺 ${t('page.health')}`} pad={false} right={<Button small kind="ghost" onClick={load}>↻</Button>}>
          {checks.map(c => (
            <Row key={c.id} icon={ICON[c.level]} title={t('health.' + c.id)}
              hint={<>{c.detail && <span class="break">{c.detail}</span>}{c.level !== 'ok' && <span class="fix">{t(`health.${c.id}_fix`)}</span>}</>} />
          ))}
        </Card>
      )}
    </div>
  )
}
