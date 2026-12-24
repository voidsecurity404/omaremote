import { useEffect, useRef, useState } from 'preact/hooks'
import type { Nav } from '../app'
import { errorText, get, post } from '../api'
import { Button, Empty, ErrorBox, Spinner } from '../components/ui'
import { t } from '../i18n'
import { poll, toast } from '../state'
import { popup } from '../telegram'
import type { ClaudeState } from '../types'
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
              <span class="claude-dir">{state?.dir}</span>
              <button type="button" class="icon-btn" onClick={restart} title={t('claude.restart')} aria-label={t('claude.restart')}>↻</button>
            </>
          }
        />
      </div>
    )
  }
  if (error) return <div class="page"><ErrorBox error={error} /></div>
  if (state && !state.enabled) {
    return <Empty icon="🤖"><p>{t('claude.off')}</p><Button kind="primary" onClick={() => nav.push('settings')}>{t('claude.settings')}</Button></Empty>
  }
  if (state?.error) return <Empty icon="🤖"><p>{t('claude.' + state.error, state.dir)}</p></Empty>
  return <Spinner label={t('claude.starting')} />
}
