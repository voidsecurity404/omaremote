import type { ComponentChildren, JSX } from 'preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import { haptic } from '../telegram'
import { toasts, useStore } from '../state'

export function Card(props: { title?: ComponentChildren; right?: ComponentChildren; children: ComponentChildren; class?: string; pad?: boolean }) {
  return (
    <section class={`card ${props.class ?? ''}`}>
      {(props.title || props.right) && (
        <header class="card-head">
          <h2>{props.title}</h2>
          {props.right}
        </header>
      )}
      <div class={props.pad === false ? '' : 'card-body'}>{props.children}</div>
    </section>
  )
}

type BtnKind = 'primary' | 'secondary' | 'danger' | 'ghost'

export function Button(props: {
  kind?: BtnKind
  onClick?: (e: MouseEvent) => void | Promise<void>
  children: ComponentChildren
  disabled?: boolean
  small?: boolean
  block?: boolean
  title?: string
  type?: 'button' | 'submit'
  class?: string
}) {
  const [busy, setBusy] = useState(false)
  const click = async (e: MouseEvent) => {
    if (busy || props.disabled || !props.onClick) return
    haptic.tap()
    const r = props.onClick(e)
    if (r && typeof (r as Promise<void>).then === 'function') {
      setBusy(true)
      try {
        await r
      } finally {
        setBusy(false)
      }
    }
  }
  return (
    <button
      type={props.type ?? 'button'}
      title={props.title}
      class={`btn btn-${props.kind ?? 'secondary'} ${props.small ? 'btn-sm' : ''} ${props.block ? 'btn-block' : ''} ${busy ? 'busy' : ''} ${props.class ?? ''}`}
      disabled={props.disabled || busy}
      onClick={click}
    >
      {busy && <span class="spinner" aria-hidden="true" />}
      <span class="btn-label">{props.children}</span>
    </button>
  )
}

export function Tile(props: { icon: string; label: string; onClick: () => void | Promise<void>; danger?: boolean; disabled?: boolean }) {
  const [busy, setBusy] = useState(false)
  return (
    <button
      type="button"
      class={`tile ${props.danger ? 'tile-danger' : ''} ${busy ? 'busy' : ''}`}
      disabled={props.disabled || busy}
      onClick={async () => {
        haptic.tap()
        const r = props.onClick()
        if (r && typeof (r as Promise<void>).then === 'function') {
          setBusy(true)
          try { await r } finally { setBusy(false) }
        }
      }}
    >
      <span class="tile-icon">{busy ? <span class="spinner" /> : props.icon}</span>
      <span class="tile-label">{props.label}</span>
    </button>
  )
}

export function Toggle(props: { checked: boolean; onChange: (v: boolean) => void; label: ComponentChildren; hint?: ComponentChildren; disabled?: boolean }) {
  return (
    <label class={`row toggle-row ${props.disabled ? 'disabled' : ''}`}>
      <span class="row-main">
        <span class="row-title">{props.label}</span>
        {props.hint && <span class="row-hint">{props.hint}</span>}
      </span>
      <input
        type="checkbox"
        class="switch"
        checked={props.checked}
        disabled={props.disabled}
        onChange={e => { haptic.tap(); props.onChange((e.target as HTMLInputElement).checked) }}
      />
    </label>
  )
}

export function Slider(props: { value: number; min?: number; max?: number; step?: number; icon: string; onCommit: (v: number) => void; disabled?: boolean; suffix?: string }) {
  const [v, setV] = useState(props.value)
  const dragging = useRef(false)
  useEffect(() => { if (!dragging.current) setV(props.value) }, [props.value])
  return (
    <div class={`slider ${props.disabled ? 'disabled' : ''}`}>
      <span class="slider-icon">{props.icon}</span>
      <input
        type="range"
        min={props.min ?? 0}
        max={props.max ?? 100}
        step={props.step ?? 1}
        value={v}
        disabled={props.disabled}
        onPointerDown={() => { dragging.current = true }}
        onInput={e => setV(Number((e.target as HTMLInputElement).value))}
        onChange={e => {
          dragging.current = false
          props.onCommit(Number((e.target as HTMLInputElement).value))
        }}
      />
      <span class="slider-value">{v}{props.suffix ?? '%'}</span>
    </div>
  )
}

export function Segmented<T extends string>(props: { value: T; options: { value: T; label: string }[]; onChange: (v: T) => void }) {
  return (
    <div class="segmented" role="tablist">
      {props.options.map(o => (
        <button
          type="button"
          role="tab"
          aria-selected={o.value === props.value}
          class={o.value === props.value ? 'active' : ''}
          onClick={() => { haptic.tap(); props.onChange(o.value) }}
        >
          {o.label}
        </button>
      ))}
    </div>
  )
}

export function Meter(props: { label: string; value: number; detail?: string; warn?: number; danger?: number }) {
  const v = Math.max(0, Math.min(100, props.value || 0))
  const level = props.danger !== undefined && v >= props.danger ? 'danger' : props.warn !== undefined && v >= props.warn ? 'warn' : ''
  return (
    <div class="meter">
      <div class="meter-top">
        <span class="meter-label">{props.label}</span>
        <span class="meter-value">{Math.round(v)}%</span>
      </div>
      <div class="meter-track"><div class={`meter-fill ${level}`} style={{ width: `${v}%` }} /></div>
      {props.detail && <div class="meter-detail">{props.detail}</div>}
    </div>
  )
}

export function Row(props: { title: ComponentChildren; hint?: ComponentChildren; right?: ComponentChildren; onClick?: () => void; icon?: string; danger?: boolean }) {
  const Tag = props.onClick ? 'button' : 'div'
  return (
    <Tag type={props.onClick ? 'button' : undefined} class={`row ${props.onClick ? 'row-click' : ''} ${props.danger ? 'row-danger' : ''}`} onClick={props.onClick ? () => { haptic.tap(); props.onClick!() } : undefined}>
      {props.icon && <span class="row-icon">{props.icon}</span>}
      <span class="row-main">
        <span class="row-title">{props.title}</span>
        {props.hint && <span class="row-hint">{props.hint}</span>}
      </span>
      {props.right !== undefined ? <span class="row-right">{props.right}</span> : props.onClick ? <span class="chev">›</span> : null}
    </Tag>
  )
}

export function Sheet(props: { open: boolean; onClose: () => void; title?: ComponentChildren; children: ComponentChildren }) {
  useEffect(() => {
    if (!props.open) return
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') props.onClose() }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [props.open])
  if (!props.open) return null
  return (
    <div class="sheet-backdrop" onClick={e => { if (e.target === e.currentTarget) props.onClose() }}>
      <div class="sheet" role="dialog" aria-modal="true">
        <div class="sheet-grip" />
        {props.title && <h3 class="sheet-title">{props.title}</h3>}
        {props.children}
      </div>
    </div>
  )
}

export function Spinner(props: { label?: string }) {
  return (
    <div class="loading">
      <span class="spinner big" />
      {props.label && <span>{props.label}</span>}
    </div>
  )
}

export function Empty(props: { icon?: string; children: ComponentChildren }) {
  return (
    <div class="empty">
      {props.icon && <div class="empty-icon">{props.icon}</div>}
      <div>{props.children}</div>
    </div>
  )
}

export function ErrorBox(props: { error: string; onRetry?: () => void }) {
  return (
    <div class="error-box">
      <span>⚠️ {props.error}</span>
      {props.onRetry && <Button small onClick={props.onRetry}>↻</Button>}
    </div>
  )
}

export function Toasts() {
  const list = useStore(toasts)
  return (
    <div class="toasts" aria-live="polite">
      {list.map(t => <div key={t.id} class={`toast toast-${t.kind}`}>{t.text}</div>)}
    </div>
  )
}

export function Field(props: { label?: string; value: string; onInput: (v: string) => void; placeholder?: string; type?: string; inputMode?: JSX.HTMLAttributes['inputMode']; onEnter?: () => void; autoFocus?: boolean; mono?: boolean; maxLength?: number }) {
  const ref = useRef<HTMLInputElement>(null)
  useEffect(() => { if (props.autoFocus) setTimeout(() => ref.current?.focus(), 60) }, [])
  return (
    <label class="field">
      {props.label && <span class="field-label">{props.label}</span>}
      <input
        ref={ref}
        class={props.mono ? 'mono' : ''}
        type={props.type ?? 'text'}
        value={props.value}
        placeholder={props.placeholder}
        inputMode={props.inputMode}
        maxLength={props.maxLength}
        autoComplete="off"
        autoCapitalize="off"
        spellcheck={false}
        onInput={e => props.onInput((e.target as HTMLInputElement).value)}
        onKeyDown={e => { if (e.key === 'Enter' && props.onEnter) { e.preventDefault(); props.onEnter() } }}
      />
    </label>
  )
}

export function Badge(props: { kind?: 'ok' | 'warn' | 'err' | 'muted'; children: ComponentChildren }) {
  return <span class={`badge badge-${props.kind ?? 'muted'}`}>{props.children}</span>
}
