import { useState } from 'preact/hooks'
import { errorText, get, post } from '../api'
import { Button, Sheet } from '../components/ui'
import { clock } from '../format'
import { t } from '../i18n'
import { copyText, toast } from '../state'
import { confirmDialog, haptic } from '../telegram'
import type { Change } from '../types'

const split = (p: string) => ({ name: p.slice(p.lastIndexOf('/') + 1), dir: p.slice(0, p.lastIndexOf('/')) || '/' })

/** What Claude did to the files, each of which can be put back. */
export function ChangesSheet({ list, onClose, onChange }: { list: Change[]; onClose: () => void; onChange: () => Promise<void> }) {
  const [open, setOpen] = useState<Change | null>(null)
  const [loading, setLoading] = useState('')

  const show = async (id: string) => {
    if (open?.id === id) { setOpen(null); return }
    setLoading(id)
    try {
      setOpen(await get<Change>(`claude/changes/${id}`))
    } catch (e) {
      const m = errorText(e)
      if (m) toast(m, 'err')
      await onChange()
    }
    setLoading('')
  }
  const act = async (c: Change, what: 'undo' | 'redo') => {
    if (what === 'undo' && !(await confirmDialog(t(c.kind === 'new' ? 'changes.undo_new_q' : 'changes.undo_q', split(c.path).name)))) return
    try {
      await post(`claude/changes/${c.id}/${what}`)
      haptic.ok()
    } catch (e) {
      const m = errorText(e)
      if (m) toast(m, 'err')
    }
    setOpen(null)
    await onChange()
  }
  const accept = async () => {
    if (!(await confirmDialog(t('changes.accept_q')))) return
    try {
      await post('claude/changes/accept', list.map(c => c.id))
      onClose()
    } catch (e) {
      const m = errorText(e)
      if (m) toast(m, 'err')
    }
    await onChange()
  }

  return (
    <Sheet open onClose={onClose} title={`✏️ ${t('changes.title')}`}>
      <div class="sheet-body">
        {!list.length && <p class="muted small">{t('changes.none')}</p>}
        {list.map(c => {
          const { name, dir } = split(c.path)
          return (
            <div class={`change ${c.undone ? 'undone' : ''}`} key={c.id}>
              <button type="button" class="change-head" onClick={() => show(c.id)}>
                <span class="change-icon">{c.undone ? '↩️' : c.kind === 'new' ? '🆕' : c.kind === 'deleted' ? '🗑' : '✏️'}</span>
                <span class="change-name"><b>{name}</b><small>{dir} · {clock(c.time)}</small></span>
                {loading === c.id ? <span class="spinner" /> : <span class="change-n"><i class="add">+{c.added}</i> <i class="del">−{c.removed}</i></span>}
              </button>
              {open?.id === c.id && (
                <>
                  {open.diff ? <Diff text={open.diff} /> : <p class="muted small">{t(open.too_big ? 'changes.big' : 'changes.binary')}</p>}
                  {open.cut && <p class="muted small">{t('changes.cut')}</p>}
                  <div class="btn-row">
                    <Button small onClick={() => copyText(c.path)}>{t('changes.path')}</Button>
                    {!open.too_big && (c.undone
                      ? <Button small onClick={() => act(c, 'redo')}>↪ {t('changes.redo')}</Button>
                      : <Button small kind="danger" onClick={() => act(c, 'undo')}>↩ {t('changes.undo')}</Button>)}
                  </div>
                </>
              )}
            </div>
          )
        })}
        {list.length > 0 && <Button block onClick={accept}>✅ {t('changes.accept')}</Button>}
        <p class="muted small">{t('changes.hint')}</p>
      </div>
    </Sheet>
  )
}

function Diff({ text }: { text: string }) {
  return (
    <div class="diff">
      {text.split('\n').map(l => {
        const c = l[0]
        if (c === '@') return <div class="hunk">{l.replace(/^@@ -\S+ \+(\d+).*$/, (_, n: string) => t('changes.line', n))}</div>
        return <div class={c === '+' ? 'add' : c === '-' ? 'del' : ''}>{l || ' '}</div>
      })}
    </div>
  )
}

export function useChanges() {
  const [list, setList] = useState<Change[]>([])
  const refresh = async () => {
    try { setList(await get<Change[]>('claude/changes')) } catch { /* the next look will do */ }
  }
  return { list, refresh }
}
