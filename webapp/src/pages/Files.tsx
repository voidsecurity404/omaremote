import { useEffect, useRef, useState } from 'preact/hooks'
import { errorText, get, post, request, uploadFile } from '../api'
import { Button, Empty, ErrorBox, Field, Sheet, Spinner } from '../components/ui'
import { bytes, dateTime } from '../format'
import { t } from '../i18n'
import { toast } from '../state'
import { confirmDialog, download, haptic } from '../telegram'
import type { FileEntry, Listing } from '../types'

const PATH_KEY = 'omaremote.filesPath'

function icon(e: FileEntry): string {
  if (e.is_dir) return '📂'
  const m = e.mime ?? ''
  if (m.startsWith('image/')) return '🖼'
  if (m.startsWith('video/')) return '🎞'
  if (m.startsWith('audio/')) return '🎵'
  if (m.includes('pdf')) return '📕'
  if (m.includes('zip') || m.includes('tar') || m.includes('compressed') || /\.(zst|xz|gz|7z|rar)$/.test(e.name)) return '🗜'
  if (/\.(sh|py|go|js|ts|rs|c|h|cpp|json|toml|ya?ml|conf|lua|md)$/.test(e.name)) return '📝'
  return '📄'
}

export function FilesPage() {
  const [path, setPath] = useState(() => localStorage.getItem(PATH_KEY) || '~')
  const [list, setList] = useState<Listing | null>(null)
  const [error, setError] = useState('')
  const [hidden, setHidden] = useState<boolean | null>(null) // null: as in the settings
  const [filter, setFilter] = useState('')
  const [selected, setSelected] = useState<FileEntry | null>(null)
  // The new name being typed; null shows the file's own name.
  const [renaming, setRenaming] = useState<string | null>(null)
  const [view, setView] = useState<{ image?: string; text?: string; cut?: boolean } | null>(null)
  const [query, setQuery] = useState('')
  const [found, setFound] = useState<{ entries: FileEntry[]; complete: boolean } | null>(null)
  const [mkdir, setMkdir] = useState<string | null>(null)
  const [uploading, setUploading] = useState(0)
  const fileInput = useRef<HTMLInputElement>(null)
  // Folders open in the order tapped, whichever answer arrives last.
  const loadSeq = useRef(0)
  const shown = useRef(path)

  const load = async (p = shown.current) => {
    const seq = ++loadSeq.current
    setError('')
    try {
      const l = await get<Listing>(`files?path=${encodeURIComponent(p)}${hidden === null ? '' : `&hidden=${hidden ? 1 : 0}`}`)
      if (seq !== loadSeq.current) return
      shown.current = l.path
      setList(l)
      setPath(l.path)
      localStorage.setItem(PATH_KEY, l.path)
    } catch (e) {
      if (seq !== loadSeq.current) return
      const m = errorText(e)
      if (m) setError(m)
      if (!list) setList({ path: p, entries: [], total: 0 })
    }
  }
  useEffect(() => { void load() }, [hidden])

  const search = async () => {
    if (!query.trim()) return setFound(null)
    try {
      setFound(await get(`files/search?path=${encodeURIComponent(list?.path ?? path)}&q=${encodeURIComponent(query)}${hidden === null ? '' : `&hidden=${hidden ? 1 : 0}`}`))
    } catch (e) {
      toast(errorText(e), 'err')
    }
  }
  const endSearch = () => { setFound(null); setQuery('') }

  const open = (e: FileEntry) => {
    haptic.tap()
    setFilter('')
    if (e.is_dir) { endSearch(); void load(e.path) }
    else {
      setRenaming(null)
      setView(null)
      setSelected(e)
    }
  }

  const crumbs = (() => {
    const p = list?.path ?? path
    const parts = p.split('/').filter(Boolean)
    const out: { label: string; path: string }[] = [{ label: '/', path: '/' }]
    let acc = ''
    for (const part of parts) {
      acc += '/' + part
      out.push({ label: part, path: acc })
    }
    return out
  })()

  const doDownload = async (e: FileEntry) => {
    try {
      const r = await post<{ url: string; name: string }>('files/link', { path: e.path })
      download(r.url, r.name)
    } catch (err) {
      toast(errorText(err), 'err')
    }
  }

  const preview = async (e: FileEntry) => {
    try {
      const res = await request<Response>('GET', `files/view?path=${encodeURIComponent(e.path)}`, { raw: true })
      if (res.headers.get('Content-Type')?.startsWith('image/')) setView({ image: URL.createObjectURL(await res.blob()) })
      else setView({ text: await res.text(), cut: res.headers.has('X-Truncated') })
    } catch (err) {
      toast(errorText(err), 'err')
    }
  }
  useEffect(() => () => { if (view?.image) URL.revokeObjectURL(view.image) }, [view])
  const closeSheet = () => { setSelected(null); setRenaming(null); setView(null) }

  const toTelegram = async (e: FileEntry) => {
    try {
      await post('files/telegram', { path: e.path })
      toast(t('files.sent'), 'ok')
    } catch (err) {
      toast(errorText(err), 'err')
    }
  }

  const remove = async (e: FileEntry) => {
    if (!(await confirmDialog(t('files.delete_q', e.name)))) return
    try {
      await post('files/delete', { path: e.path })
      toast(t('files.deleted'), 'ok')
      setFound(f => f && { ...f, entries: f.entries.filter(x => x.path !== e.path) })
      setSelected(null)
      void load()
    } catch (err) {
      toast(errorText(err), 'err')
    }
  }

  const rename = async (e: FileEntry) => {
    const name = (renaming ?? '').trim()
    if (!name || name === e.name) return
    try {
      const dir = e.path.slice(0, e.path.length - e.name.length)
      await post('files/rename', { from: e.path, to: dir + name })
      setSelected(null)
      setRenaming(null)
      void load()
    } catch (err) {
      toast(errorText(err), 'err')
    }
  }

  const createDir = async () => {
    const name = (mkdir ?? '').trim()
    if (!name) return
    try {
      await post('files/mkdir', { path: `${list?.path ?? path}/${name}` })
      setMkdir(null)
      void load()
    } catch (err) {
      toast(errorText(err), 'err')
    }
  }

  const upload = async (files: FileList | null) => {
    if (!files || files.length === 0) return
    const dir = list?.path ?? path
    setUploading(files.length)
    let ok = 0
    for (const f of Array.from(files)) {
      try {
        await uploadFile(f, dir)
        ok++
      } catch (err) {
        toast(`${f.name}: ${errorText(err)}`, 'err')
      }
      setUploading(n => n - 1)
    }
    if (ok) toast(t('files.uploaded', String(ok)), 'ok')
    if (fileInput.current) fileInput.current.value = ''
    if (shown.current === dir) void load()
  }

  if (!list) return <Spinner label={t('loading')} />
  const showsHidden = !!list.hidden
  const entries = found ? found.entries : list.entries.filter(e => !filter || e.name.toLowerCase().includes(filter.toLowerCase()))

  return (
    <div class="page files">
      <div class="crumbs">
        {crumbs.map((c, i) => (
          <button type="button" class="crumb" onClick={() => { endSearch(); void load(c.path) }}>{i === 0 ? '⌂/' : c.label}</button>
        ))}
      </div>
      <div class="files-actions">
        <Button small onClick={() => load('~')}>🏠</Button>
        <Button small onClick={() => load('~/Downloads')}>⬇️</Button>
        {list.parent && <Button small onClick={() => load(list.parent!)}>⬆️</Button>}
        <Button small onClick={() => setHidden(!showsHidden)}>{showsHidden ? '🙈' : '👁'}</Button>
        <Button small onClick={() => setMkdir('')}>📁＋</Button>
        <Button small kind="primary" onClick={() => fileInput.current?.click()}>{uploading ? `⏫ ${uploading}` : `⏫ ${t('files.upload')}`}</Button>
        <input ref={fileInput} type="file" multiple hidden onChange={e => upload((e.target as HTMLInputElement).files)} />
      </div>
      <div class="inline-form">
        <Field value={query} onInput={v => { setQuery(v); if (!v) setFound(null) }} placeholder={t('files.search')} onEnter={search} />
        {found ? <Button onClick={endSearch}>✕</Button> : <Button onClick={search}>🔎</Button>}
      </div>
      {found && <p class="muted small">{t(found.complete ? 'files.found' : 'files.found_some', String(found.entries.length))}</p>}
      {!found && list.entries.length > 12 && <Field value={filter} onInput={setFilter} placeholder={t('files.filter')} />}
      {error && <ErrorBox error={error} onRetry={() => load()} />}
      {entries.length === 0 ? (
        <Empty icon="🗂">{t('files.empty')}</Empty>
      ) : (
        <div class="file-list">
          {entries.map(e => (
            <button type="button" class={`file ${e.hidden ? 'hidden' : ''}`} onClick={() => open(e)}>
              <span class="file-icon">{icon(e)}</span>
              <span class="file-main">
                <span class="file-name">{e.name}{e.symlink ? ' ↪' : ''}</span>
                <span class="file-meta">{found ? e.path.slice(0, -e.name.length - 1) || '/' : e.is_dir ? dateTime(e.mod_time) : `${bytes(e.size)} · ${dateTime(e.mod_time)}`}</span>
              </span>
              {!e.is_dir && <span class="chev">⋯</span>}
            </button>
          ))}
          {!found && list.total > list.entries.length && !showsHidden && <div class="muted small center">{t('files.hidden_count', String(list.total - list.entries.length))}</div>}
        </div>
      )}

      <Sheet open={!!selected} onClose={closeSheet} title={selected ? `${icon(selected)} ${selected.name}` : ''}>
        {selected && (
          <div class="sheet-body">
            <p class="muted small mono break">{selected.path}</p>
            {found && <Button block onClick={() => { const dir = selected.path.slice(0, -selected.name.length - 1) || '/'; closeSheet(); endSearch(); void load(dir) }}>📂 {t('files.show_folder')}</Button>}
            <p class="muted small">{bytes(selected.size)} · {selected.mode} · {dateTime(selected.mod_time)}</p>
            {view?.image && <img class="shot" src={view.image} alt={selected.name} />}
            {view?.text !== undefined && <pre class="output">{view.text || t('files.empty_file')}{view.cut ? '\n…' : ''}</pre>}
            {!view && <Button block onClick={() => preview(selected)}>👁 {t('files.view')}</Button>}
            <Button kind="primary" block onClick={() => doDownload(selected)}>⬇️ {t('files.download')}</Button>
            <Button block onClick={() => toTelegram(selected)}>📤 {t('files.to_tg')}</Button>
            <div class="inline-form">
              <Field value={renaming ?? selected.name} onInput={setRenaming} onEnter={() => rename(selected)} />
              <Button onClick={() => rename(selected)}>✏️</Button>
            </div>
            <Button kind="danger" block onClick={() => remove(selected)}>🗑 {t('files.delete')}</Button>
          </div>
        )}
      </Sheet>
      <Sheet open={mkdir !== null} onClose={() => setMkdir(null)} title={`📁 ${t('files.new_folder')}`}>
        <div class="sheet-body">
          <Field value={mkdir ?? ''} onInput={setMkdir} autoFocus onEnter={createDir} placeholder={t('files.folder_name')} />
          <Button kind="primary" block onClick={createDir}>{t('create')}</Button>
        </div>
      </Sheet>
    </div>
  )
}
