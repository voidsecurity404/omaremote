import { useEffect, useState } from 'preact/hooks'
import { errorText, get, post, put } from '../api'
import { Button, Card, Empty, Field, Sheet, Spinner, Toggle } from '../components/ui'
import { t } from '../i18n'
import { toast } from '../state'
import { confirmDialog, haptic } from '../telegram'
import type { ExecResult, Macro } from '../types'

const blank: Macro = { id: '', name: '', icon: '⚙️', command: '', confirm: false }

function slug(s: string) {
  return s.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 32) || 'macro-' + Date.now().toString(36)
}

/** The first macros as one-tap buttons for the home page. */
export function MacroTiles({ onAll }: { onAll: () => void }) {
  const [list, setList] = useState<Macro[]>([])
  const [result, setResult] = useState<{ name: string; r: ExecResult } | null>(null)
  useEffect(() => { get<Macro[]>('macros').then(l => setList(l ?? [])).catch(() => {}) }, [])
  if (!list.length) return null
  return (
    <Card title={t('page.macros')} right={<Button small kind="ghost" onClick={onAll}>{t('macros.all')} ›</Button>}>
      <div class="chips">
        {list.slice(0, 6).map(m => <Button small onClick={async () => {
          if (m.confirm && !(await confirmDialog(t('macros.run_q', m.name)))) return
          try {
            const r = await post<ExecResult>(`macros/${m.id}/run`)
            setResult({ name: m.name, r })
          } catch (e) {
            toast(errorText(e), 'err')
          }
        }}>{m.icon || '⚙️'} {m.name}</Button>)}
      </div>
      <Sheet open={!!result} onClose={() => setResult(null)} title={result?.name}>
        <div class="sheet-body">
          <span class={result?.r.exit_code === 0 ? 'ok-text' : 'err-text'}>exit {result?.r.exit_code}</span>
          <pre class="output">{result?.r.output || t('exec.no_output')}</pre>
        </div>
      </Sheet>
    </Card>
  )
}

export function MacrosPage() {
  const [list, setList] = useState<Macro[] | null>(null)
  const [edit, setEdit] = useState<Macro | null>(null)
  const [isNew, setIsNew] = useState(false)
  const [result, setResult] = useState<{ name: string; r: ExecResult } | null>(null)

  const load = () => get<Macro[]>('macros').then(l => setList(l ?? [])).catch(e => toast(errorText(e), 'err'))
  useEffect(() => { void load() }, [])

  const run = async (m: Macro) => {
    if (m.confirm && !(await confirmDialog(t('macros.run_q', m.name)))) return
    try {
      const r = await post<ExecResult>(`macros/${m.id}/run`)
      setResult({ name: m.name, r })
      if (r.exit_code === 0) haptic.ok()
      else haptic.err()
    } catch (e) {
      const msg = errorText(e)
      if (msg) toast(msg, 'err')
    }
  }

  const save = async (next: Macro[]) => {
    try {
      setList(await put<Macro[]>('macros', next))
      setEdit(null)
      toast(t('saved'), 'ok')
    } catch (e) {
      const msg = errorText(e)
      if (msg) toast(msg, 'err')
    }
  }

  const submit = async () => {
    if (!edit || !list) return
    // "Test!" and "Test?" give the same id: number the later one.
    const wanted = slug(edit.name)
    let id = edit.id || wanted
    for (let n = 2; isNew && list.some(x => x.id === id); n++) id = `${wanted.slice(0, 28)}-${n}`
    const m = { ...edit, id }
    if (!m.name.trim() || !m.command.trim()) {
      toast(t('macros.required'), 'err')
      return
    }
    const next = isNew ? [...list, m] : list.map(x => (x.id === m.id ? m : x))
    await save(next)
  }

  const remove = async () => {
    if (!edit || !list) return
    if (!(await confirmDialog(t('macros.delete_q', edit.name)))) return
    await save(list.filter(x => x.id !== edit.id))
  }

  if (!list) return <Spinner label={t('loading')} />
  return (
    <div class="page">
      {list.length === 0 ? <Empty icon="⚙️">{t('macros.empty')}</Empty> : (
        <div class="macro-grid">
          {list.map(m => (
            <div class="macro">
              <button type="button" class="macro-run" onClick={() => run(m)}>
                <span class="macro-icon">{m.icon || '⚙️'}</span>
                <span class="macro-name">{m.name}</span>
              </button>
              <button type="button" class="macro-edit" onClick={() => { setIsNew(false); setEdit({ ...m }) }}>✏️</button>
            </div>
          ))}
        </div>
      )}
      <Button kind="primary" block onClick={() => { setIsNew(true); setEdit({ ...blank }) }}>＋ {t('macros.add')}</Button>

      {result && (
        <Card title={result.name} right={<span class={result.r.exit_code === 0 ? 'ok-text' : 'err-text'}>exit {result.r.exit_code}</span>}>
          <pre class="output">{result.r.output || t('exec.no_output')}</pre>
        </Card>
      )}

      <Sheet open={!!edit} onClose={() => setEdit(null)} title={isNew ? t('macros.add') : t('macros.edit')}>
        {edit && (
          <div class="sheet-body">
            <div class="inline-form">
              <Field value={edit.icon ?? ''} onInput={v => setEdit({ ...edit, icon: v })} maxLength={4} />
              <Field value={edit.name} onInput={v => setEdit({ ...edit, name: v })} placeholder={t('macros.name')} />
            </div>
            <label class="field">
              <span class="field-label">{t('macros.command')}</span>
              <textarea class="mono" rows={4} value={edit.command} spellcheck={false} onInput={e => setEdit({ ...edit, command: (e.target as HTMLTextAreaElement).value })} />
            </label>
            <Toggle label={t('macros.confirm')} checked={!!edit.confirm} onChange={v => setEdit({ ...edit, confirm: v })} />
            <Button kind="primary" block onClick={submit}>{t('save')}</Button>
            {!isNew && <Button kind="danger" block onClick={remove}>{t('delete')}</Button>}
          </div>
        )}
      </Sheet>
    </div>
  )
}
