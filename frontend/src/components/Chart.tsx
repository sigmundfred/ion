import { useEffect, useMemo, useRef, useState } from 'react'
import { api, ApiError, type Sample } from '../api'

const RANGES = [
  ['6h', '6 h'],
  ['24h', '24 h'],
  ['7d', '7 j'],
  ['30d', '30 j'],
] as const

const fmtTime = (t: number, span: number) =>
  new Date(t).toLocaleString('fr-FR', span > 2 * 86400e3 ? { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' } : { hour: '2-digit', minute: '2-digit' })

const fmtNum = (v: number) => v.toLocaleString('fr-FR', { maximumFractionDigits: 1 })

/** History chart of one attribute, fetched from the core (InfluxDB behind it). */
export function HistoryChart({ dev, attr, unit, height = 160, initialRange = '24h', showRanges = true }: { dev: string; attr: string; unit?: string; height?: number; initialRange?: string; showRanges?: boolean }) {
  const [range, setRange] = useState(initialRange)
  const [data, setData] = useState<{ points: Sample[]; from: number; to: number; numeric: boolean } | null>(null)
  const [err, setErr] = useState<string | null>(null)

  useEffect(() => {
    let alive = true
    const load = () =>
      api
        .history(dev, attr, range)
        .then((r) => alive && (setData(r), setErr(null)))
        .catch((e) => alive && setErr(e instanceof ApiError && e.code === 'history_disabled' ? 'Historique désactivé : le core n’a pas de base InfluxDB configurée.' : String(e.message ?? e)))
    load()
    const t = setInterval(load, 60_000)
    return () => {
      alive = false
      clearInterval(t)
    }
  }, [dev, attr, range])

  return (
    <div className="history">
      {showRanges && (
        <div className="ranges">
          {RANGES.map(([k, l]) => (
            <button key={k} className={`small ${range === k ? 'on' : ''}`} onClick={() => setRange(k)}>
              {l}
            </button>
          ))}
        </div>
      )}
      {err ? <p className="hint">{err}</p> : data ? <Chart {...data} unit={unit} height={height} /> : <p className="hint">Chargement…</p>}
    </div>
  )
}

export function Chart({ points, from, to, numeric, unit, height }: { points: Sample[]; from: number; to: number; numeric: boolean; unit?: string; height: number }) {
  const box = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(300)
  const [hover, setHover] = useState<number | null>(null)

  useEffect(() => {
    const el = box.current
    if (!el) return
    const ro = new ResizeObserver(([e]) => setWidth(Math.max(120, e.contentRect.width)))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const pts = useMemo(
    () => points.map((p) => ({ t: p.t, v: typeof p.v === 'boolean' ? (p.v ? 1 : 0) : typeof p.v === 'number' ? p.v : NaN, raw: p.v })).filter((p) => !Number.isNaN(p.v)),
    [points],
  )
  const pad = { l: 40, r: 10, t: 8, b: 20 }
  const w = width - pad.l - pad.r
  const h = height - pad.t - pad.b
  let lo = numeric ? Math.min(...pts.map((p) => p.v)) : 0
  let hi = numeric ? Math.max(...pts.map((p) => p.v)) : 1
  if (!Number.isFinite(lo)) [lo, hi] = [0, 1]
  if (hi - lo < 1e-9) [lo, hi] = [lo - 1, hi + 1]
  const span = to - from
  const x = (t: number) => pad.l + ((t - from) / span) * w
  const y = (v: number) => pad.t + h - ((v - lo) / (hi - lo)) * h

  let path = ''
  pts.forEach((p, i) => {
    if (numeric) path += `${i ? 'L' : 'M'}${x(p.t).toFixed(1)},${y(p.v).toFixed(1)}`
    else path += i ? `H${x(p.t).toFixed(1)}V${y(p.v).toFixed(1)}` : `M${x(p.t).toFixed(1)},${y(p.v).toFixed(1)}`
  })
  // A value holds until the next change: carry the last one to the end of the range.
  if (pts.length) path += `H${x(Math.min(to, Date.now())).toFixed(1)}`

  const near = hover === null || !pts.length ? null : pts.reduce((a, b) => (Math.abs(b.t - hover) < Math.abs(a.t - hover) ? b : a))
  const label = (v: unknown) => (typeof v === 'number' ? `${fmtNum(v)}${unit ? ' ' + unit : ''}` : typeof v === 'boolean' ? (v ? 'oui' : 'non') : String(v))

  return (
    <div className="chart" ref={box} style={{ height }}>
      {pts.length === 0 ? (
        <p className="hint">Aucune valeur sur cette période.</p>
      ) : (
        <svg
          width={width}
          height={height}
          role="img"
          aria-label={`Historique, ${pts.length} valeurs`}
          onPointerMove={(e) => {
            const r = e.currentTarget.getBoundingClientRect()
            const px = e.clientX - r.left
            setHover(px < pad.l ? null : from + ((px - pad.l) / w) * span)
          }}
          onPointerLeave={() => setHover(null)}
        >
          <line className="grid" x1={pad.l} x2={pad.l + w} y1={pad.t + h} y2={pad.t + h} />
          <line className="grid" x1={pad.l} x2={pad.l + w} y1={pad.t} y2={pad.t} />
          <text className="axis" x={pad.l - 6} y={pad.t + 4} textAnchor="end">
            {numeric ? fmtNum(hi) : 'oui'}
          </text>
          <text className="axis" x={pad.l - 6} y={pad.t + h + 3} textAnchor="end">
            {numeric ? fmtNum(lo) : 'non'}
          </text>
          <text className="axis" x={pad.l} y={height - 4}>
            {fmtTime(from, span)}
          </text>
          <text className="axis" x={pad.l + w} y={height - 4} textAnchor="end">
            {fmtTime(to, span)}
          </text>
          <path className="series" d={path} />
          {near && (
            <g>
              <line className="cross" x1={x(near.t)} x2={x(near.t)} y1={pad.t} y2={pad.t + h} />
              <circle className="dot" cx={x(near.t)} cy={y(near.v)} r={4} />
              <g transform={`translate(${Math.min(Math.max(x(near.t), pad.l + 60), pad.l + w - 60)},${pad.t + 2})`}>
                <rect className="tip" x={-60} y={0} width={120} height={32} rx={4} />
                <text className="tip-v" x={0} y={14} textAnchor="middle">
                  {label(near.raw)}
                </text>
                <text className="tip-t" x={0} y={27} textAnchor="middle">
                  {new Date(near.t).toLocaleString('fr-FR', { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' })}
                </text>
              </g>
            </g>
          )}
        </svg>
      )}
    </div>
  )
}
