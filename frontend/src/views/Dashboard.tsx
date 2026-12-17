import { useEffect, useMemo, useRef, useState } from 'react'
import type { Widget } from '../api'
import { useStore } from '../store'
import { useHome } from '../home'
import { attrsOf, deviceIcon, labelOf } from '../devices'
import { compact, place } from '../layout'
import { AttrCard, DeviceCard } from '../components/DeviceCard'
import DeviceDetail from '../components/DeviceDetail'

const ROW = 90
const GAP = 10

type Drag = { id: string; mode: 'move' | 'resize'; px: number; py: number; orig: Widget }

/** Favourites on a grid; in edit mode tiles can be moved, resized and removed. */
export default function Dashboard() {
  const devices = useStore((s) => s.devices)
  const { cols, widgets } = useHome((s) => s.dashboard)
  const setWidgets = useHome((s) => s.setWidgets)
  const saveDashboard = useHome((s) => s.saveDashboard)
  const [edit, setEdit] = useState(false)
  const [adding, setAdding] = useState(false)
  const [open, setOpen] = useState<string | null>(null)
  const [width, setWidth] = useState(1000)
  const [drag, setDrag] = useState<Drag | null>(null)
  const [preview, setPreview] = useState<Widget | null>(null)
  const box = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const el = box.current
    if (!el) return
    const ro = new ResizeObserver(([e]) => setWidth(e.contentRect.width))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const narrow = width < 640
  const colW = (width - GAP * (cols - 1)) / cols
  const shown = useMemo(() => (drag && preview ? place(widgets, preview) : widgets), [widgets, drag, preview])
  const rows = Math.max(0, ...shown.map((w) => w.y + w.h))

  const onPointerMove = (e: React.PointerEvent) => {
    if (!drag) return
    const dx = Math.round((e.clientX - drag.px) / (colW + GAP))
    const dy = Math.round((e.clientY - drag.py) / (ROW + GAP))
    const o = drag.orig
    const next =
      drag.mode === 'move'
        ? { ...o, x: Math.min(Math.max(0, o.x + dx), cols - o.w), y: Math.max(0, o.y + dy) }
        : { ...o, w: Math.min(Math.max(1, o.w + dx), cols - o.x), h: Math.min(Math.max(1, o.h + dy), 8) }
    if (!preview || next.x !== preview.x || next.y !== preview.y || next.w !== preview.w || next.h !== preview.h) setPreview(next)
  }
  const onPointerUp = () => {
    if (drag && preview) {
      setWidgets(place(widgets, preview))
      saveDashboard()
    }
    setDrag(null)
    setPreview(null)
  }
  const start = (e: React.PointerEvent, w: Widget, mode: Drag['mode']) => {
    if (!edit || narrow) return
    e.preventDefault()
    e.stopPropagation()
    ;(e.currentTarget as HTMLElement).setPointerCapture?.(e.pointerId)
    setDrag({ id: w.id, mode, px: e.clientX, py: e.clientY, orig: w })
    setPreview(w)
  }

  const ordered = [...shown].sort((a, b) => a.y - b.y || a.x - b.x)
  const current = open ? devices[open] : undefined

  return (
    <div className="page">
      <header className="page-head">
        <h1>Tableau de bord</h1>
        {edit && (
          <button onClick={() => setAdding(true)} className="primary">
            Ajouter un favori
          </button>
        )}
        <button onClick={() => setEdit(!edit)} className={edit ? 'primary' : ''} disabled={narrow && !edit}>
          {edit ? 'Terminer' : 'Modifier'}
        </button>
      </header>
      {widgets.length === 0 && (
        <p className="hint">
          Aucun favori pour l’instant. Cliquez sur « Modifier » puis « Ajouter un favori », ou sur l’étoile ☆ d’un objet ou d’une donnée.
        </p>
      )}
      <div
        ref={box}
        className={`grid ${edit ? 'editing' : ''} ${narrow ? 'narrow' : ''}`}
        style={narrow ? undefined : { height: rows * (ROW + GAP), backgroundSize: edit ? `${colW + GAP}px ${ROW + GAP}px` : undefined }}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerUp}
        onPointerCancel={onPointerUp}
      >
        {ordered.map((w) => {
          const d = devices[w.dev]
          const style = narrow
            ? { height: w.h * ROW }
            : { left: w.x * (colW + GAP), top: w.y * (ROW + GAP), width: w.w * colW + (w.w - 1) * GAP, height: w.h * ROW + (w.h - 1) * GAP }
          return (
            <div key={w.id} className={`tile ${drag?.id === w.id ? 'dragging' : ''}`} style={style} onPointerDown={(e) => start(e, w, 'move')}>
              {d ? (
                w.attr ? (
                  <AttrCard d={d} attr={w.attr} height={style.height} onOpen={() => !edit && setOpen(d.id)} />
                ) : (
                  <DeviceCard d={d} onOpen={() => !edit && setOpen(d.id)} />
                )
              ) : (
                <div className="card missing">
                  Objet introuvable
                  <code>{w.dev}</code>
                </div>
              )}
              {edit && !narrow && (
                <>
                  <button
                    className="tile-remove"
                    title="Retirer"
                    onPointerDown={(e) => e.stopPropagation()}
                    onClick={() => {
                      setWidgets(compact(widgets.filter((x) => x.id !== w.id)))
                      saveDashboard()
                    }}
                  >
                    ×
                  </button>
                  <span className="tile-resize" title="Redimensionner" onPointerDown={(e) => start(e, w, 'resize')} />
                </>
              )}
            </div>
          )
        })}
      </div>
      {adding && <AddFavourite onClose={() => setAdding(false)} />}
      {current && (
        <div className="modal-bg" onClick={() => setOpen(null)}>
          <div className="modal wide" onClick={(e) => e.stopPropagation()}>
            <DeviceDetail d={current} onClose={() => setOpen(null)} />
          </div>
        </div>
      )}
    </div>
  )
}

function AddFavourite({ onClose }: { onClose: () => void }) {
  const devices = useStore((s) => s.devices)
  const addFavourite = useHome((s) => s.addFavourite)
  const widgets = useHome((s) => s.dashboard.widgets)
  const [q, setQ] = useState('')
  const has = (dev: string, attr?: string) => widgets.some((w) => w.dev === dev && (w.attr ?? '') === (attr ?? ''))
  const needle = q.trim().toLowerCase()
  const list = Object.values(devices)
    .filter((d) => !needle || [d.name, d.id, d.room].some((x) => x?.toLowerCase().includes(needle)))
    .sort((a, b) => (a.room || '~').localeCompare(b.room || '~') || (a.name || a.id).localeCompare(b.name || b.id))
  return (
    <div className="modal-bg" onClick={onClose}>
      <div className="modal wide" onClick={(e) => e.stopPropagation()}>
        <h2>Ajouter un favori</h2>
        <input type="search" autoFocus placeholder="Rechercher un objet" value={q} onChange={(e) => setQ(e.target.value)} />
        <ul className="fav-picker">
          {list.map((d) => (
            <li key={d.id}>
              <div className="row">
                <span className="icon">{deviceIcon(d)}</span>
                <strong>{d.name || d.id}</strong>
                <span className="hint">{d.room}</span>
                <button className="small" disabled={has(d.id)} onClick={() => addFavourite(d.id)}>
                  {has(d.id) ? 'ajouté' : 'Objet entier'}
                </button>
              </div>
              <div className="chips">
                {attrsOf(d).map((a) => (
                  <button key={a.path} className="small" disabled={has(d.id, a.path)} onClick={() => addFavourite(d.id, a.path)}>
                    {labelOf(a.path)}
                  </button>
                ))}
              </div>
            </li>
          ))}
        </ul>
        <div className="actions">
          <button onClick={onClose}>Fermer</button>
        </div>
      </div>
    </div>
  )
}
