import { useEffect, useState } from 'preact/hooks'
import { errorText, get } from '../api'
import { Card, Empty, ErrorBox, Segmented, Spinner } from '../components/ui'
import { rate } from '../format'
import { t } from '../i18n'
import { poll } from '../state'
import type { HistoryPoint } from '../types'

const H = 100

function at(sec: number) {
  return new Date(sec * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
}

/** One measure over time: a line, its scale, and the value under the finger. */
function LineChart(props: { title: string; points: HistoryPoint[]; from: number; to: number; pick: (p: HistoryPoint) => number | undefined; format: (v: number) => string; max?: number }) {
  const [hover, setHover] = useState<number | null>(null)
  const pts = props.points.flatMap(p => { const v = props.pick(p); return v === undefined ? [] : [{ t: p.t, v }] })
  if (!pts.length) return null
  const peak = Math.max(...pts.map(p => p.v))
  const max = props.max ?? Math.max(1024, peak * 1.15)
  const span = Math.max(1, props.to - props.from)
  const x = (s: number) => ((s - props.from) / span) * 100
  const y = (v: number) => H - (Math.min(v, max) / max) * H
  // The line breaks where the computer was off or asleep.
  const step = pts.length > 2 ? pts.slice(1).map((p, i) => p.t - pts[i].t).sort((a, b) => a - b)[Math.floor((pts.length - 1) / 2)] : 60
  const parts: { t: number; v: number }[][] = []
  pts.forEach((p, i) => {
    if (i === 0 || p.t - pts[i - 1].t > step * 2.5) parts.push([])
    parts[parts.length - 1].push(p)
  })
  const line = (s: typeof pts) => s.map((p, i) => `${i ? 'L' : 'M'}${x(p.t).toFixed(2)} ${y(p.v).toFixed(2)}`).join('') + (s.length === 1 ? 'h0.4' : '')
  const cur = hover === null ? null : pts.reduce((a, b) => (Math.abs(b.t - hover) < Math.abs(a.t - hover) ? b : a))
  const last = pts[pts.length - 1]
  const move = (e: PointerEvent) => {
    const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
    setHover(props.from + ((e.clientX - r.left) / r.width) * span)
  }
  return (
    <Card title={props.title} right={
      <span class="chart-now">{cur ? <><small>{at(cur.t)}</small> {props.format(cur.v)}</> : <><small>{t('hist.peak')} {props.format(peak)}</small> {props.format(last.v)}</>}</span>
    }>
      <div class="chart" role="img" aria-label={`${props.title}: ${props.format(last.v)}, ${t('hist.peak')} ${props.format(peak)}`}
        onPointerMove={move} onPointerDown={move} onPointerLeave={() => setHover(null)}>
        <span class="chart-max">{props.format(max)}</span>
        <svg viewBox={`0 0 100 ${H}`} preserveAspectRatio="none" aria-hidden="true">
          {[0, H / 2, H].map(g => <line class="chart-grid" x1="0" x2="100" y1={g} y2={g} />)}
          {parts.map(s => <path class="chart-area" d={`${line(s)}L${x(s[s.length - 1].t).toFixed(2)} ${H}L${x(s[0].t).toFixed(2)} ${H}Z`} />)}
          {parts.map(s => <path class="chart-line" d={line(s)} />)}
        </svg>
        {cur && <span class="chart-cross" style={{ left: `${x(cur.t)}%` }} />}
        {cur && <span class="chart-dot" style={{ left: `${x(cur.t)}%`, top: `${y(cur.v)}%` }} />}
      </div>
      <div class="chart-axis"><span>{at(props.from)}</span><span>{at(props.from + span / 2)}</span><span>{at(props.to)}</span></div>
    </Card>
  )
}

const percent = (v: number) => `${Math.round(v)}%`

export function HistoryPage() {
  const [hours, setHours] = useState<'1' | '6' | '24'>('1')
  const [data, setData] = useState<HistoryPoint[] | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    let live = true
    const stop = poll(() => {
      get<HistoryPoint[]>(`history?hours=${hours}`).then(d => { if (live) { setData(d); setError('') } }).catch(e => { if (live) setError(errorText(e)) })
    }, 30000)
    return () => { live = false; stop() }
  }, [hours])
  const to = Math.max(Date.now() / 1000, data?.[data.length - 1]?.t ?? 0)
  const chart = { points: data ?? [], from: to - Number(hours) * 3600, to }
  return (
    <div class="page">
      <Segmented value={hours} onChange={setHours} options={(['1', '6', '24'] as const).map(h => ({ value: h, label: t('hist.hours', h) }))} />
      {error && <ErrorBox error={error} />}
      {!data ? !error && <Spinner label={t('loading')} /> : data.length === 0 ? <Empty icon="📈">{t('hist.empty')}</Empty> : (
        <>
          <LineChart {...chart} title="CPU" pick={p => p.cpu} format={percent} max={100} />
          <LineChart {...chart} title={t('hist.memory')} pick={p => p.mem} format={percent} max={100} />
          <LineChart {...chart} title={t('hist.temp')} pick={p => p.temp} format={v => `${Math.round(v)}°C`} max={110} />
          <LineChart {...chart} title={`↓ ${t('hist.down')}`} pick={p => p.rx} format={rate} />
          <LineChart {...chart} title={`↑ ${t('hist.up')}`} pick={p => p.tx} format={rate} />
          <LineChart {...chart} title={t('dash.battery')} pick={p => p.bat} format={percent} max={100} />
          <details class="chart-table">
            <summary>{t('hist.table')}</summary>
            <table>
              <thead><tr><th /><th>CPU</th><th>RAM</th><th>°C</th><th>↓</th><th>↑</th></tr></thead>
              <tbody>{[...data].reverse().map(p => <tr><td>{at(p.t)}</td><td>{percent(p.cpu)}</td><td>{percent(p.mem)}</td><td>{p.temp === undefined ? '—' : Math.round(p.temp)}</td><td>{rate(p.rx)}</td><td>{rate(p.tx)}</td></tr>)}</tbody>
            </table>
          </details>
        </>
      )}
    </div>
  )
}
