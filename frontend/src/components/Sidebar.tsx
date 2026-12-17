import { useStore } from '../store'
import { useState } from 'react'
import { DeviceLine, groupDevices } from './ObjectPicker'
import { categoryLabel, categoryOrder } from '../typing'

export default function Sidebar({ onAdd }: { onAdd: (type: string) => void }) {
  const automations = useStore((s) => s.automations)
  const meta = useStore((s) => s.meta)
  const dirty = useStore((s) => s.dirty)
  const open = useStore((s) => s.open)
  const newAutomation = useStore((s) => s.newAutomation)
  const types = useStore((s) => s.types)

  const devices = useStore((s) => s.devices)
  const [tab, setTab] = useState<'objects' | 'blocks'>('objects')
  const [q, setQ] = useState('')
  const rooms = groupDevices(devices, q)

  const confirmLeave = () => !dirty || window.confirm('Les modifications non enregistrées seront perdues. Continuer ?')

  const create = () => {
    if (!confirmLeave()) return
    const name = window.prompt('Nom de la nouvelle automatisation')
    if (!name) return
    const base = name
      .normalize('NFD')
      .replace(/[̀-ͯ]/g, '')
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-+|-+$/g, '')
      .slice(0, 60) || 'automatisation'
    let id = base
    let n = 2
    while (automations.some((a) => a.id === id)) id = `${base}-${n++}`
    newAutomation(id, name)
  }

  const byCat = categoryOrder.map((c) => [c, Object.values(types).filter((t) => t.category === c)] as const)

  return (
    <aside className="sidebar">
      <section>
        <header>
          <h2>Automatisations</h2>
          <button className="small" onClick={create}>+ Nouvelle</button>
        </header>
        <ul className="autos">
          {automations.map((a) => (
            <li key={a.id} className={meta?.id === a.id ? 'active' : ''} onClick={() => confirmLeave() && open(a)}>
              <span className={`state ${a.enabled === false ? 'off' : 'on'}`} />
              {a.name || a.id}
            </li>
          ))}
          {automations.length === 0 && <li className="empty">Aucune pour l’instant</li>}
        </ul>
      </section>
      {meta && (
        <nav className="tabs">
          <button className={tab === 'objects' ? 'active' : ''} onClick={() => setTab('objects')}>
            Objets
          </button>
          <button className={tab === 'blocks' ? 'active' : ''} onClick={() => setTab('blocks')}>
            Blocs
          </button>
        </nav>
      )}
      {meta && tab === 'objects' && (
        <section className="palette objects">
          <input placeholder="Chercher un objet, une pièce…" value={q} onChange={(e) => setQ(e.target.value)} />
          <p className="hint">Glissez un objet sur le canevas pour choisir quoi en faire.</p>
          {rooms.map((g) => (
            <div key={g.room}>
              <h3>{g.room}</h3>
              {g.list.map((d) => (
                <div
                  key={d.id}
                  className="obj-item"
                  draggable
                  onDragStart={(e) => {
                    e.dataTransfer.setData('application/ion-device', d.id)
                    e.dataTransfer.effectAllowed = 'move'
                  }}
                  title={d.id}
                >
                  <DeviceLine d={d} />
                </div>
              ))}
            </div>
          ))}
          {rooms.length === 0 && <p className="hint">Aucun objet.</p>}
        </section>
      )}
      {meta && tab === 'blocks' && (
        <section className="palette">
          <p className="hint">Glissez sur le canevas, ou Maj+A.</p>
          {byCat.map(([cat, list]) => (
            <div key={cat}>
              <h3>{categoryLabel[cat]}</h3>
              {list.map((t) => (
                <div
                  key={t.type}
                  className={`pal-item cat-${t.category}`}
                  draggable
                  onDragStart={(e) => {
                    e.dataTransfer.setData('application/ion-block', t.type)
                    e.dataTransfer.effectAllowed = 'move'
                  }}
                  onDoubleClick={() => onAdd(t.type)}
                  title={t.type}
                >
                  {t.label}
                </div>
              ))}
            </div>
          ))}
        </section>
      )}
    </aside>
  )
}
