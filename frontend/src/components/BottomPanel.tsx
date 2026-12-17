import { useState } from 'react'
import { useStore } from '../store'

function describe(e: ReturnType<typeof useStore.getState>['events'][number], name: (d?: string) => string) {
  switch (e.type) {
    case 'attr.changed':
      return `${name(e.dev)} · ${e.attr} = ${JSON.stringify(e.value)}`
    case 'signal':
      return `${name(e.dev)} · ${e.sig} ${e.data ? JSON.stringify(e.data) : ''}`
    case 'node.online':
    case 'node.offline':
      return `nœud ${e.node} ${e.type === 'node.online' ? 'connecté' : 'déconnecté'}`
    default:
      return `${e.type} ${e.dev ?? ''}`
  }
}

export default function BottomPanel() {
  const errors = useStore((s) => s.errors)
  const warnings = useStore((s) => s.warnings)
  const events = useStore((s) => s.events)
  const devices = useStore((s) => s.devices)
  const [tab, setTab] = useState<'errors' | 'events'>('events')
  const [open, setOpen] = useState(true)
  const current = errors.length && tab === 'events' && open ? 'errors' : tab
  const name = (d?: string) => (d && devices[d]?.name) || d || ''

  return (
    <div className={`bottom ${open ? 'open' : ''}`}>
      <nav>
        <button className={current === 'errors' ? 'active' : ''} onClick={() => (setTab('errors'), setOpen(true))}>
          Erreurs {errors.length > 0 && <span className="badge">{errors.length}</span>}
          {warnings.length > 0 && <span className="badge warn">{warnings.length}</span>}
        </button>
        <button className={current === 'events' ? 'active' : ''} onClick={() => (setTab('events'), setOpen(true))}>
          Événements en direct
        </button>
        <button className="fold" onClick={() => setOpen(!open)}>
          {open ? '▾' : '▴'}
        </button>
      </nav>
      {open && (
        <ul>
          {current === 'errors' &&
            (errors.length ? errors.map((e, i) => <li key={i} className="error">{e}</li>) : warnings.length === 0 && <li className="empty">Aucune erreur.</li>)}
          {current === 'errors' && warnings.map((w, i) => <li key={`w${i}`} className="warning">⚠ {w.node} : {w.msg}</li>)}
          {current === 'events' &&
            (events.length ? (
              events.map((e, i) => (
                <li key={i}>
                  <time>{new Date(e.ts).toLocaleTimeString()}</time> {describe(e, name)}
                </li>
              ))
            ) : (
              <li className="empty">En attente d’événements du core…</li>
            ))}
        </ul>
      )}
    </div>
  )
}
