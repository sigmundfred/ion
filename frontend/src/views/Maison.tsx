import { useMemo, useState } from 'react'
import type { Room } from '../api'
import { useStore } from '../store'
import { useHome } from '../home'
import { NO_ROOM } from '../devices'
import { DeviceCard } from '../components/DeviceCard'
import DeviceDetail from '../components/DeviceDetail'

/** The house, room by room, and the room list management. */
export default function Maison() {
  const devices = useStore((s) => s.devices)
  const rooms = useHome((s) => s.rooms)
  const saveRooms = useHome((s) => s.saveRooms)
  const [editing, setEditing] = useState(false)
  const [open, setOpen] = useState<string | null>(null)
  const [newRoom, setNewRoom] = useState('')

  const byRoom = useMemo(() => {
    const m: Record<string, typeof list> = {}
    const list = Object.values(devices).sort((a, b) => (a.name || a.id).localeCompare(b.name || b.id))
    for (const d of list) (m[(d.room || '').toLowerCase()] ??= []).push(d)
    return m
  }, [devices])

  const update = (next: Room[]) => saveRooms(next)
  const move = (i: number, by: number) => {
    const next = [...rooms]
    const [r] = next.splice(i, 1)
    next.splice(i + by, 0, r)
    update(next)
  }
  const unassigned = byRoom[''] ?? []
  const current = open ? devices[open] : undefined

  return (
    <div className="page">
      <header className="page-head">
        <h1>Maison</h1>
        <button onClick={() => setEditing(!editing)} className={editing ? 'primary' : ''}>
          {editing ? 'Terminer' : 'Gérer les pièces'}
        </button>
      </header>

      {editing && (
        <section className="rooms-admin">
          <p className="hint">
            Renommer une pièce déplace ses objets ; supprimer une pièce laisse ses objets « {NO_ROOM} ». Les pièces en italique viennent des connecteurs et ne sont pas encore enregistrées.
          </p>
          <ul>
            {rooms.map((r, i) => (
              <li key={r.id} className={r.discovered ? 'discovered' : ''}>
                <input
                  defaultValue={r.name}
                  onBlur={(e) => {
                    const name = e.target.value.trim()
                    if (name && name !== r.name) update(rooms.map((x) => (x.id === r.id ? { ...x, name } : x)))
                  }}
                  onKeyDown={(e) => e.key === 'Enter' && (e.target as HTMLInputElement).blur()}
                />
                <span className="hint">{r.devices ?? 0} objet(s)</span>
                <button className="small" disabled={i === 0} onClick={() => move(i, -1)} aria-label="Monter">
                  ↑
                </button>
                <button className="small" disabled={i === rooms.length - 1} onClick={() => move(i, 1)} aria-label="Descendre">
                  ↓
                </button>
                <button className="small danger" onClick={() => window.confirm(`Supprimer la pièce « ${r.name} » ?`) && update(rooms.filter((x) => x.id !== r.id))}>
                  Supprimer
                </button>
              </li>
            ))}
          </ul>
          <form
            onSubmit={(e) => {
              e.preventDefault()
              const name = newRoom.trim()
              if (!name || rooms.some((r) => r.name.toLowerCase() === name.toLowerCase())) return
              update([...rooms, { id: '', name }])
              setNewRoom('')
            }}
          >
            <input placeholder="Nouvelle pièce" value={newRoom} onChange={(e) => setNewRoom(e.target.value)} />
            <button className="primary" disabled={!newRoom.trim()}>
              Ajouter
            </button>
          </form>
        </section>
      )}

      {rooms.map((r) => (
        <section key={r.id} className="room">
          <h2>
            {r.name} <span className="hint">{(byRoom[r.name.toLowerCase()] ?? []).length}</span>
          </h2>
          <div className="cards">
            {(byRoom[r.name.toLowerCase()] ?? []).map((d) => (
              <DeviceCard key={d.id} d={d} showRoom={false} onOpen={() => setOpen(d.id)} />
            ))}
            {(byRoom[r.name.toLowerCase()] ?? []).length === 0 && <p className="hint">Aucun objet. Choisissez la pièce d’un objet depuis sa fiche.</p>}
          </div>
        </section>
      ))}
      {unassigned.length > 0 && (
        <section className="room">
          <h2>
            {NO_ROOM} <span className="hint">{unassigned.length}</span>
          </h2>
          <div className="cards">
            {unassigned.map((d) => (
              <DeviceCard key={d.id} d={d} onOpen={() => setOpen(d.id)} />
            ))}
          </div>
        </section>
      )}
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
