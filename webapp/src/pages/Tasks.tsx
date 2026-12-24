import { useEffect, useRef, useState } from 'preact/hooks'
import { ApiError, del, errorText, get, post, put } from '../api'
import { Button, Card, Empty, ErrorBox, Field, Row, Segmented, Sheet, Spinner, Toggle } from '../components/ui'
import { clock, dateTime } from '../format'
import { t, weekday } from '../i18n'
import { copyText, poll, toast } from '../state'
import { confirmDialog, haptic } from '../telegram'
import type { Plan, TaskList, TaskRun } from '../types'

const ICON: Record<TaskRun['state'], string> = { running: '⏳', done: '✅', failed: '❌', stopped: '⏹', lost: '⚠️' }
const KIND = { shell: '⌨️', claude: '🤖', process: '🔔', power: '⚡' }
const POWER = ['shutdown', 'reboot', 'suspend', 'lock'] as const

function lasted(r: TaskRun): string {
  const s = Math.max(0, Math.round(((r.ended ? Date.parse(r.ended) : Date.now()) - Date.parse(r.started)) / 1000))
  return s < 60 ? `${s}s` : s < 3600 ? `${Math.floor(s / 60)}m ${s % 60}s` : `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`
}

function when(p: Plan): string {
  if (p.date) return `${p.date.split('-').reverse().slice(0, 2).join('.')} ${p.time}`
  const days = p.days.length === 0 || p.days.length === 7 ? t('tasks.daily') : [1, 2, 3, 4, 5, 6, 0].filter(d => p.days.includes(d)).map(weekday).join(' ')
  return `${days} ${p.time}`
}

type When = 'now' | 'once' | 'repeat'
interface Draft { plan: Plan; when: When; notify: boolean; isNew: boolean }

export function TasksPage() {
  const [data, setData] = useState<TaskList | null>(null)
  const [error, setError] = useState('')
  const [open, setOpen] = useState('')
  const [draft, setDraft] = useState<Draft | null>(null)

  const load = () => get<TaskList>('tasks').then(d => { setData(d); setError('') }).catch(e => setError(errorText(e)))
  useEffect(() => poll(load, 2500), [])

  const attempt = async (fn: () => Promise<unknown>, ok?: string) => {
    try {
      await fn()
      haptic.ok()
      if (ok) toast(ok, 'ok')
      void load()
      return true
    } catch (e) {
      toast(errorText(e), 'err')
      return false
    }
  }

  if (!data) return error ? <div class="page"><ErrorBox error={error} onRetry={load} /></div> : <Spinner label={t('loading')} />
  const [today, clockNow] = data.now.split('T')
  const begin = (kind: Plan['kind'] = 'shell', command = '') => setDraft({
    isNew: true, notify: true, when: 'now',
    plan: { id: '', name: '', kind, command, time: clockNow, date: today, days: [], enabled: true },
  })

  const submit = async () => {
    if (!draft) return
    const { plan: p } = draft
    const ok = draft.when === 'now'
      ? await attempt(() => post('tasks', { kind: p.kind, name: p.name, command: p.command, notify: draft.notify }), t('tasks.started'))
      : await attempt(() => put('plans', {
          id: p.id, name: p.name, kind: p.kind, command: p.command, time: p.time, enabled: true,
          date: draft.when === 'once' ? p.date : '', days: draft.when === 'once' ? [] : p.days,
        }), t('saved'))
    if (ok) setDraft(null)
  }

  const edit = (patch: Partial<Plan>) => setDraft(d => d && { ...d, plan: { ...d.plan, ...patch } })
  const p = draft?.plan
  const finished = data.runs.some(r => r.state !== 'running')

  return (
    <div class="page">
      {error && <ErrorBox error={error} onRetry={load} />}
      <Button kind="primary" block onClick={() => begin()}>＋ {t('tasks.new')}</Button>
      {data.runs.length === 0 && data.plans.length === 0 && <Empty icon="⏱">{t('tasks.empty')}</Empty>}

      {data.plans.length > 0 && (
        <Card title={`📅 ${t('tasks.plans')}`} pad={false}>
          {data.plans.map(x => (
            <div class="plan" key={x.id}>
              <Row
                icon={KIND[x.kind]} title={x.kind === 'power' ? t(`power.${x.command}_title`) : x.name}
                hint={`${when(x)}${x.enabled && x.next ? ` · ${t('tasks.next', dateTime(x.next))}` : ''}`}
                right={<span />}
                onClick={() => setDraft({ isNew: false, notify: true, when: x.date ? 'once' : 'repeat', plan: { ...x, date: x.date || today } })}
              />
              <input type="checkbox" class="switch" checked={x.enabled} aria-label={x.name}
                onChange={() => attempt(() => put('plans', { ...x, next: undefined, last: undefined, enabled: !x.enabled }))} />
            </div>
          ))}
        </Card>
      )}

      {data.runs.length > 0 && (
        <Card title={`⏱ ${t('tasks.runs')}`} pad={false} right={finished ? <Button small kind="ghost" onClick={async () => { await attempt(() => del('tasks')) }}>{t('tasks.clear')}</Button> : undefined}>
          {data.runs.map(r => (
            <Row key={r.id} icon={ICON[r.state]} title={`${KIND[r.kind]} ${r.name}`}
              hint={`${t('tasks.' + r.state)} · ${lasted(r)} · ${dateTime(r.started)}${r.state === 'failed' && r.exit_code > 0 ? ` · exit ${r.exit_code}` : ''}`}
              onClick={() => setOpen(r.id)} />
          ))}
        </Card>
      )}

      <RunSheet id={open} onClose={() => setOpen('')} onAgain={r => { setOpen(''); begin(r.kind === 'claude' ? 'claude' : 'shell', r.command) }} />

      <Sheet open={!!draft} onClose={() => setDraft(null)} title={draft?.isNew ? t('tasks.new') : t('tasks.edit')}>
        {draft && p && (
          <div class="sheet-body">
            <Segmented value={p.kind} onChange={kind => {
              edit({ kind, command: kind === 'power' ? 'shutdown' : p.kind === 'power' ? '' : p.command })
              if (kind === 'power' && draft.when === 'now') setDraft(d => d && { ...d, when: 'once' })
            }} options={[
              { value: 'shell' as Plan['kind'], label: `⌨️ ${t('tasks.shell')}` },
              { value: 'claude' as Plan['kind'], label: '🤖 Claude' },
              { value: 'power' as Plan['kind'], label: `⚡ ${t('page.power')}` },
            ]} />
            {p.kind === 'power' ? (
              <div class="chips">
                {POWER.map(a => <Button small kind={p.command === a ? 'primary' : 'secondary'} onClick={() => edit({ command: a })}>{t(`power.${a}_title`)}</Button>)}
              </div>
            ) : (
              <label class="field">
                <textarea class={p.kind === 'shell' ? 'mono' : ''} rows={3} value={p.command} spellcheck={false} autoCapitalize="off"
                  placeholder={t(p.kind === 'claude' ? 'tasks.prompt' : 'tasks.command')}
                  onInput={e => edit({ command: (e.target as HTMLTextAreaElement).value })} />
              </label>
            )}
            {p.kind === 'claude' && <p class="muted small">{t('tasks.claude_hint')}</p>}
            <Segmented value={draft.when} onChange={w => setDraft({ ...draft, when: w })} options={[
              ...(draft.isNew && p.kind !== 'power' ? [{ value: 'now' as When, label: t('tasks.now') }] : []),
              { value: 'once' as When, label: t('tasks.once') },
              { value: 'repeat' as When, label: t('tasks.repeat') },
            ]} />
            {draft.when !== 'now' && (
              <>
                <div class="inline-form">
                  {draft.when === 'once' && <Field type="date" value={p.date ?? ''} onInput={v => edit({ date: v })} />}
                  <Field type="time" value={p.time} onInput={v => edit({ time: v.slice(0, 5) })} />
                </div>
                {draft.when === 'repeat' && (
                  <div class="chips days">
                    {[1, 2, 3, 4, 5, 6, 0].map(d => {
                      const on = p.days.length === 0 || p.days.includes(d)
                      return <Button small kind={on ? 'primary' : 'secondary'} onClick={() => {
                        const all = p.days.length ? p.days : [0, 1, 2, 3, 4, 5, 6]
                        const days = on ? all.filter(x => x !== d) : [...all, d]
                        if (days.length) edit({ days: days.length === 7 ? [] : days })
                      }}>{weekday(d)}</Button>
                    })}
                  </div>
                )}
                <p class="muted small">{t('tasks.clock_hint', clockNow)}</p>
              </>
            )}
            {p.kind !== 'power' && <Field value={p.name} onInput={v => edit({ name: v })} placeholder={t('tasks.name')} maxLength={60} />}
            {draft.when === 'now' && <Toggle label={t('tasks.notify')} checked={draft.notify} onChange={v => setDraft({ ...draft, notify: v })} />}
            <Button kind="primary" block disabled={!p.command.trim()} onClick={submit}>{draft.when === 'now' ? `▶ ${t('tasks.start')}` : t('save')}</Button>
            {!draft.isNew && (
              <div class="row-buttons">
                {p.kind !== 'power' && <Button onClick={async () => { if (await attempt(() => post(`plans/${p.id}/run`), t('tasks.started'))) setDraft(null) }}>▶ {t('tasks.run_now')}</Button>}
                <Button kind="danger" onClick={async () => {
                  if (await confirmDialog(t('tasks.delete_q')) && await attempt(() => del(`plans/${p.id}`))) setDraft(null)
                }}>{t('delete')}</Button>
              </div>
            )}
          </div>
        )}
      </Sheet>
    </div>
  )
}

/** One run with its output, which grows while the run goes on. */
function RunSheet({ id, onClose, onAgain }: { id: string; onClose: () => void; onAgain: (r: TaskRun) => void }) {
  const [run, setRun] = useState<TaskRun | null>(null)
  const out = useRef<HTMLPreElement>(null)
  useEffect(() => {
    setRun(null)
    if (!id) return
    let over = false
    const stop = poll(() => {
      if (over) return
      get<TaskRun>(`tasks/${id}`).then(r => {
        over = over || r.state !== 'running'
        setRun(r)
      }).catch(e => {
        // A refused PIN must not be asked for again every second.
        if (e instanceof ApiError) {
          over = true
          onClose()
          toast(errorText(e), 'err')
        }
      })
    }, 1500)
    return () => { over = true; stop() }
  }, [id])
  useEffect(() => {
    if (run?.state === 'running' && out.current) out.current.scrollTop = out.current.scrollHeight
  }, [run])
  return (
    <Sheet open={!!id} onClose={onClose} title={run ? `${ICON[run.state]} ${run.name}` : '…'}>
      {!run ? <Spinner /> : (
        <div class="sheet-body">
          <p class="muted small">{t('tasks.' + run.state)} · {lasted(run)} · {clock(run.started)}{run.state === 'failed' ? ` · exit ${run.exit_code}` : ''}</p>
          {run.kind !== 'process' && run.command !== run.name && <p class="muted small mono break">{run.command}</p>}
          {run.kind !== 'process' && <pre class="output task-output" ref={out}>{run.output || t(run.state === 'running' ? 'tasks.no_output_yet' : 'exec.no_output')}</pre>}
          <div class="row-buttons">
            {run.output && <Button onClick={() => copyText(run.output!)}>📋 {t('clip.copy')}</Button>}
            {run.state !== 'running' && run.kind !== 'process' && <Button onClick={() => onAgain(run)}>↻ {t('tasks.again')}</Button>}
            {run.state === 'running' && <Button kind="danger" onClick={async () => {
              try { await post(`tasks/${run.id}/stop`); onClose() } catch (e) { toast(errorText(e), 'err') }
            }}>⏹ {t('tasks.stop')}</Button>}
          </div>
        </div>
      )}
    </Sheet>
  )
}
