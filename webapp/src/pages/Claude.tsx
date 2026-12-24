import { useEffect, useRef, useState } from 'preact/hooks'
import type { Nav } from '../app'
import { errorText, get, post } from '../api'
import { Button, Empty, ErrorBox, Field, Row, Sheet, Spinner } from '../components/ui'
import { t } from '../i18n'
import { poll, toast } from '../state'
import { popup } from '../telegram'
import type { ClaudeDir, ClaudeState } from '../types'
import { TermView } from './Terminal'

/** The Claude Code session that the computer keeps running. */
export function ClaudePage({ nav }: { nav: Nav }) {
  const [state, setState] = useState<ClaudeState | null>(null)
  const [error, setError] = useState('')
  const [id, setId] = useState('')
  // A session that ended is still listed for a moment before the next starts.
  const ended = useRef('')

  useEffect(() => {
    if (id) return
    return poll(() => {
      get<ClaudeState>('claude').then(s => {
        setState(s)
        setError('')
        if (s.id && s.id !== ended.current) setId(s.id)
      }).catch(e => setError(errorText(e)))
    }, 1500)
  }, [id])

  const onExit = () => {
    ended.current = id
    setId('')
  }

  const [dirs, setDirs] = useState<ClaudeDir[] | null>(null)
  const [custom, setCustom] = useState('')
  const chooseDir = async () => {
    try {
      setDirs(await get<ClaudeDir[]>('claude/dirs'))
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }
  const moveTo = async (dir: string) => {
    setDirs(null)
    if (!dir.trim() || dir === state?.dir) return
    try {
      await post('claude/dir', { dir })
      setState(s => s && { ...s, dir })
      setCustom('')
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }
  const dirSheet = (
    <Sheet open={!!dirs} onClose={() => setDirs(null)} title={`📂 ${t('claude.where')}`}>
      <div class="sheet-body">
        <p class="muted small">{t('claude.where_hint')}</p>
        <div class="inline-form">
          <Field value={custom} onInput={setCustom} placeholder="~/Work/project" mono onEnter={() => moveTo(custom)} />
          <Button onClick={() => moveTo(custom)}>▶</Button>
        </div>
        <div class="dir-list">
          {dirs?.map(d => <Row key={d.path} icon={d.path === state?.dir ? '✅' : d.recent ? '💬' : '📂'} title={d.path.split('/').pop() || '/'} hint={<span class="mono break">{d.path}</span>} onClick={() => moveTo(d.path)} />)}
        </div>
      </div>
    </Sheet>
  )

  const restart = async () => {
    const how = await popup(t('claude.restart'), t('claude.restart_q'), [
      { id: 'continue', type: 'default', text: t('claude.continue') },
      { id: 'fresh', type: 'destructive', text: t('claude.fresh') },
      { id: '', type: 'cancel' },
    ])
    if (!how) return
    try {
      await post('claude/restart', { fresh: how === 'fresh' })
    } catch (e) {
      const m = errorText(e)
      if (m) toast(m, 'err')
    }
  }

  if (id) {
    return (
      <div class="term-page">
        <TermView
          key={id} id={id} onExit={onExit} claude
          toolbar={
            <>
              <button type="button" class="claude-dir" onClick={chooseDir} title={t('claude.where')}>📂 {state?.dir.split('/').pop() || '/'}</button>
              <button type="button" class="icon-btn" onClick={restart} title={t('claude.restart')} aria-label={t('claude.restart')}>↻</button>
            </>
          }
        />
        {dirSheet}
      </div>
    )
  }
  if (error) return <div class="page"><ErrorBox error={error} /></div>
  if (state && !state.enabled) {
    return <Empty icon="🤖"><p>{t('claude.off')}</p><Button kind="primary" onClick={() => nav.push('settings')}>{t('claude.settings')}</Button></Empty>
  }
  if (state?.error) return <Empty icon="🤖"><p>{t('claude.' + state.error, state.dir)}</p><Button onClick={chooseDir}>📂 {t('claude.where')}</Button>{dirSheet}</Empty>
  return <Spinner label={t('claude.starting')} />
}
