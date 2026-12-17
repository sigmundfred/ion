import { useEffect, useMemo, useRef, useState } from 'react'
import type { Device, NodeType } from '../api'
import { useStore } from '../store'
import { deviceDetail, deviceName, matches, membersOf } from '../devices'
import { categoryLabel, categoryOrder } from '../typing'

export type Pick = { type: string; params?: Record<string, unknown> }
type Entry = Pick & { key: string; label: string; category: string; hint?: string }

/** Blocks already set up for a device: its changes, signals, commands and values. */
export function deviceEntries(d: Device, types: Record<string, NodeType>): Entry[] {
  const out: Entry[] = []
  const add = (type: string, param: string, label: (m: string) => string, kind: 'attrs' | 'cmds' | 'signals') => {
    if (!types[type]) return
    for (const g of membersOf(d, kind)) {
      for (const m of g.items) {
        out.push({ key: `${type} ${d.id} ${m.path}`, type, params: { dev: d.id, [param]: m.path }, label: label(m.label), category: types[type].category, hint: g.label })
      }
    }
  }
  add('trigger.attr', 'attr', (m) => `Quand « ${m} » change`, 'attrs')
  add('trigger.signal', 'sig', (m) => `Quand « ${m} »`, 'signals')
  add('action.call', 'cmd', (m) => m, 'cmds')
  add('data.attr', 'attr', (m) => `Valeur : ${m}`, 'attrs')
  return out
}

const MAX = 60

/** Block search menu, opened with Shift+A or a right click on the canvas (as in
 * Blender). With `dev`, it lists what that device can do; without, a search also
 * looks into every real device. */
export default function AddMenu({ x, y, dev, onPick, onClose }: { x: number; y: number; dev?: string; onPick: (p: Pick) => void; onClose: () => void }) {
  const types = useStore((s) => s.types)
  const devices = useStore((s) => s.devices)
  const [q, setQ] = useState('')
  const [idx, setIdx] = useState(0)
  const input = useRef<HTMLInputElement>(null)
  const active = useRef<HTMLLIElement>(null)
  useEffect(() => {
    input.current?.focus()
  }, [])
  useEffect(() => {
    active.current?.scrollIntoView({ block: 'nearest' })
  }, [idx])
  const device = dev ? devices[dev] : undefined

  const { list, more } = useMemo(() => {
    const needle = q.trim()
    let all: Entry[]
    if (device) {
      all = deviceEntries(device, types).filter((e) => !needle || matches(needle, e.label, e.hint))
    } else {
      all = Object.values(types)
        .filter((t) => !needle || matches(needle, t.label, t.type))
        .sort((a, b) => categoryOrder.indexOf(a.category) - categoryOrder.indexOf(b.category) || a.label.localeCompare(b.label))
        .map((t) => ({ key: t.type, type: t.type, label: t.label, category: t.category }))
      if (needle.length >= 2) {
        for (const d of Object.values(devices)) {
          for (const e of deviceEntries(d, types)) {
            if (matches(needle, deviceName(d), d.room, e.label, e.hint)) all.push({ ...e, label: `${deviceName(d)} · ${e.label}` })
          }
        }
      }
    }
    return { list: all.slice(0, MAX), more: Math.max(0, all.length - MAX) }
  }, [types, devices, device, q])

  return (
    <div className="add-menu" style={{ left: x, top: y }} onMouseDown={(e) => e.stopPropagation()}>
      {device && (
        <header title={device.id}>
          {deviceName(device)} <span>{deviceDetail(device)}</span>
        </header>
      )}
      <input
        ref={input}
        placeholder={device ? 'Que faire avec cet objet ?' : 'Ajouter un bloc, ou chercher un objet…'}
        value={q}
        onChange={(e) => {
          setQ(e.target.value)
          setIdx(0)
        }}
        onKeyDown={(e) => {
          if (e.key === 'Escape') onClose()
          if (e.key === 'ArrowDown') (e.preventDefault(), setIdx((i) => Math.min(i + 1, list.length - 1)))
          if (e.key === 'ArrowUp') (e.preventDefault(), setIdx((i) => Math.max(i - 1, 0)))
          if (e.key === 'Enter' && list[idx]) onPick(list[idx])
        }}
      />
      <ul>
        {list.map((e, i) => (
          <li key={e.key} ref={i === idx ? active : undefined} className={i === idx ? 'active' : ''} onMouseMove={() => setIdx(i)} onClick={() => onPick(e)}>
            <span className={`dot cat-${e.category}`} />
            <span className="lbl">{e.label}</span>
            <span className="cat">{e.hint ?? categoryLabel[e.category]}</span>
          </li>
        ))}
        {list.length === 0 && <li className="empty">Aucun bloc</li>}
        {more > 0 && <li className="empty">et {more} autres : précisez la recherche</li>}
      </ul>
    </div>
  )
}
