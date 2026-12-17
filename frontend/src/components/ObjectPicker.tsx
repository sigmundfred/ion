import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import type { Device } from '../api'
import { useStore } from '../store'
import { deviceDetail, deviceIcon, deviceName, formatValue, isOnline, mainAttr, matches, membersOf, NO_ROOM, type MemberKind } from '../devices'
import { attrDecl } from '../typing'

/** Devices matching a search, grouped by room (devices without a room last). */
export function groupDevices(devices: Record<string, Device>, query: string, filter?: (d: Device) => boolean) {
  // with a search, names that match come before ids, models and addresses
  const rank = (d: Device) => (query.trim() && !matches(query, deviceName(d), d.room) ? 1 : 0)
  const rooms = new Map<string, Device[]>()
  for (const d of Object.values(devices)) {
    if (Object.keys(d.caps ?? {}).length === 0) continue // seen on the bus but never described
    if (filter && !filter(d)) continue
    if (query.trim() && !matches(query, deviceName(d), d.room, d.id, deviceDetail(d))) continue
    const room = d.room || NO_ROOM
    rooms.set(room, [...(rooms.get(room) ?? []), d])
  }
  return [...rooms.entries()]
    .map(([room, list]) => ({ room, list: list.sort((a, b) => rank(a) - rank(b) || deviceName(a).localeCompare(deviceName(b)) || a.id.localeCompare(b.id)) }))
    .sort((a, b) => Number(a.room === NO_ROOM) - Number(b.room === NO_ROOM) || a.room.localeCompare(b.room))
}

export function DeviceLine({ d }: { d: Device }) {
  const online = useStore((s) => isOnline(d, s.coreNodes, true))
  const attr = mainAttr(d)
  return (
    <>
      <span className="o-icon">{deviceIcon(d)}</span>
      <span className="o-text">
        <span className="o-name">{deviceName(d)}</span>
        <span className="o-detail">{deviceDetail(d)}</span>
      </span>
      {online ? (
        attr && d.state?.[attr] !== undefined && <span className="o-live">{formatValue(d.state[attr], attrDecl({ [d.id]: d }, d.id, attr), attr)}</span>
      ) : (
        <span className="o-off">hors ligne</span>
      )}
    </>
  )
}

type Props = {
  value: unknown
  onChange: (id: string | undefined) => void
  need?: MemberKind
  filter?: (d: Device) => boolean
}

/** Searchable list of the real devices, opened from a block. */
export default function ObjectPicker({ value, onChange, need, filter }: Props) {
  const devices = useStore((s) => s.devices)
  const [anchor, setAnchor] = useState<HTMLElement | null>(null)
  const id = typeof value === 'string' ? value : ''
  const d = devices[id]

  return (
    <>
      <button type="button" className={`nodrag field obj-button ${id && !d ? 'missing' : ''}`} title={id || undefined} onClick={(e) => setAnchor(anchor ? null : e.currentTarget)}>
        {d ? (
          <>
            <span>{deviceIcon(d)}</span> {deviceName(d)}
          </>
        ) : id ? (
          `${id} (inconnu)`
        ) : (
          'choisir un objet'
        )}
      </button>
      {anchor && (
        <Popup
          anchor={anchor}
          current={id}
          filter={(x) => (!need || membersOf(x, need).length > 0) && (!filter || filter(x))}
          onClose={() => setAnchor(null)}
          onPick={(nv) => {
            setAnchor(null)
            onChange(nv)
          }}
        />
      )}
    </>
  )
}

const WIDTH = 320
const HEIGHT = 360

function Popup({ anchor, current, filter, onPick, onClose }: { anchor: HTMLElement; current: string; filter: (d: Device) => boolean; onPick: (id: string) => void; onClose: () => void }) {
  const devices = useStore((s) => s.devices)
  const [q, setQ] = useState('')
  const [idx, setIdx] = useState(0)
  const box = useRef<HTMLDivElement>(null)
  const input = useRef<HTMLInputElement>(null)
  const [pos] = useState(() => {
    const r = anchor.getBoundingClientRect()
    const below = r.bottom + 4 + HEIGHT <= window.innerHeight
    return {
      left: Math.max(8, Math.min(r.left, window.innerWidth - WIDTH - 8)),
      top: below ? r.bottom + 4 : Math.max(8, Math.min(r.top - HEIGHT - 4, window.innerHeight - HEIGHT - 8)),
    }
  })
  // the caller's filter is a new function on each render: it only depends on the block, not on the search
  const groups = useMemo(() => groupDevices(devices, q, filter), [devices, q]) // eslint-disable-line react-hooks/exhaustive-deps
  const flat = groups.flatMap((g) => g.list)

  useEffect(() => {
    input.current?.focus({ preventScroll: true })
    const out = (e: Event) => {
      if (!box.current?.contains(e.target as Node) && !anchor.contains(e.target as Node)) onClose()
    }
    // capture: the canvas stops these events when it pans or zooms
    window.addEventListener('pointerdown', out, true)
    window.addEventListener('wheel', out, true)
    return () => {
      window.removeEventListener('pointerdown', out, true)
      window.removeEventListener('wheel', out, true)
    }
  }, [anchor, onClose])

  useLayoutEffect(() => {
    box.current?.querySelector('li.active')?.scrollIntoView({ block: 'nearest' })
  }, [idx])

  return createPortal(
    <div className="obj-popup" ref={box} style={{ ...pos, width: WIDTH, maxHeight: HEIGHT }}>
      <input
        ref={input}
        placeholder="Chercher un objet, une pièce…"
        value={q}
        onChange={(e) => {
          setQ(e.target.value)
          setIdx(0)
        }}
        onKeyDown={(e) => {
          e.stopPropagation()
          if (e.key === 'Escape') onClose()
          if (e.key === 'ArrowDown') (e.preventDefault(), setIdx((i) => Math.min(i + 1, flat.length - 1)))
          if (e.key === 'ArrowUp') (e.preventDefault(), setIdx((i) => Math.max(i - 1, 0)))
          if (e.key === 'Enter' && flat[idx]) onPick(flat[idx].id)
        }}
      />
      <div className="obj-list">
        {groups.map((g) => (
          <section key={g.room}>
            <h4>{g.room}</h4>
            <ul>
              {g.list.map((d) => (
                <li
                  key={d.id}
                  title={d.id}
                  className={`${flat[idx]?.id === d.id ? 'active' : ''} ${d.id === current ? 'current' : ''}`}
                  onMouseMove={() => setIdx(flat.indexOf(d))}
                  onClick={() => onPick(d.id)}
                >
                  <DeviceLine d={d} />
                </li>
              ))}
            </ul>
          </section>
        ))}
        {flat.length === 0 && <p className="empty">Aucun objet ne convient.</p>}
      </div>
    </div>,
    document.body,
  )
}
