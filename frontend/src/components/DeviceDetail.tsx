import { Fragment, useState } from 'react'
import { api, type Device } from '../api'
import { attrsOf, isCamera, isWireGuardServer, capLabel, formatValue, isNumeric, isOnline, labelOf } from '../devices'
import { histKey, useHome } from '../home'
import { useStore } from '../store'
import { CameraPanel } from './Camera'
import { WireGuardPanel } from './WireGuard'
import Controls from './Controls'
import { HistoryChart } from './Chart'
import ObjectPicker from './ObjectPicker'
import { SeenAgo } from './Seen'

/** Which of two devices should stand for the merged object: the one with
 * home-automation capabilities rather than a network view (same rule as the core). */
function homeScore(d: Device) {
  return Object.entries(d.caps ?? {}).reduce((n, [c, decl]) => n + (c.startsWith('x-') ? 0 : 2) + (Object.keys(decl.cmds ?? {}).length ? 1 : 0), 0)
}

/** Full view of a device: identity, room, controls, attributes, history settings. */
export default function DeviceDetail({ d, onClose }: { d: Device; onClose?: () => void }) {
  const coreNodes = useStore((s) => s.coreNodes)
  const online = isOnline(d, coreNodes)
  const rooms = useHome((s) => s.rooms)
  const history = useHome((s) => s.history)
  const historyEnabled = useHome((s) => s.historyStatus?.enabled ?? false)
  const widgets = useHome((s) => s.dashboard.widgets)
  const toggleHistory = useHome((s) => s.toggleHistory)
  const addFavourite = useHome((s) => s.addFavourite)
  const removeFavourite = useHome((s) => s.removeFavourite)
  const loadRooms = useHome((s) => s.loadRooms)
  const reload = useStore((s) => s.loadCatalog)
  const [edited, setName] = useState<string | null>(null) // name being typed
  const name = edited ?? d.name ?? ''
  const [open, setOpen] = useState<string | null>(null)
  const [msg, setMsg] = useState<string | null>(null)

  const fav = (attr?: string) => widgets.some((w) => w.dev === d.id && (w.attr ?? '') === (attr ?? ''))
  const rename = async (newName: string) => {
    try {
      await api.rename(d.id, newName)
      setMsg(null)
    } catch (e) {
      setMsg(e instanceof Error ? e.message : String(e))
    }
    await reload()
  }
  const run = async (f: () => Promise<unknown>) => {
    try {
      await f()
      setMsg(null)
    } catch (e) {
      setMsg(e instanceof Error ? e.message : String(e))
    }
    await Promise.all([reload(), loadRooms()])
  }
  const devices = useStore((s) => s.devices)
  /** Merge this device with another one; the object keeps the id of the more "home automation" of the two. */
  const associate = (other?: string) => {
    const o = other ? devices[other] : undefined
    if (!o) return
    const [obj, dev] = homeScore(o) > homeScore(d) ? [o.id, d.id] : [d.id, o.id]
    run(() => api.link(obj, dev)).then(() => {
      if (obj !== d.id) location.hash = `#/objets/${encodeURIComponent(obj)}`
    })
  }
  const members = d.members ?? []

  const roomId = rooms.find((r) => r.name === d.room)?.id ?? ''
  const setRoom = async (id: string) => {
    try {
      await api.setRoom(d.id, id)
      setMsg(null)
    } catch (e) {
      setMsg(e instanceof Error ? e.message : String(e))
    }
    await Promise.all([reload(), loadRooms()])
  }

  return (
    <div className="detail">
      <header>
        <input className="name" value={name} placeholder={d.id} onChange={(e) => setName(e.target.value)} onBlur={() => {
            if (name !== (d.name ?? '')) rename(name)
            setName(null)
          }} onKeyDown={(e) => e.key === 'Enter' && (e.target as HTMLInputElement).blur()} />
        <button className={`star ${fav() ? 'on' : ''}`} title={fav() ? 'Retirer du tableau de bord' : 'Ajouter au tableau de bord'} onClick={() => (fav() ? removeFavourite(d.id) : addFavourite(d.id))}>
          {fav() ? '★' : '☆'}
        </button>
        {onClose && (
          <button className="small" onClick={onClose}>
            Fermer
          </button>
        )}
      </header>
      <dl className="meta">
        <dt>Identifiant</dt>
        <dd>
          <code>{d.id}</code>
        </dd>
        <dt>Pièce</dt>
        <dd>
          <select value={roomId} onChange={(e) => setRoom(e.target.value)}>
            <option value="">— sans pièce —</option>
            {rooms.map((r) => (
              <option key={r.id} value={r.id}>
                {r.name}
              </option>
            ))}
          </select>
        </dd>
        {members.length === 0 ? (
          <>
            <dt>Connecteur</dt>
            <dd>
              {d.node} <span className={`state ${online ? '' : 'off'}`}>{online ? 'en ligne' : 'hors ligne'}</span>
            </dd>
          </>
        ) : (
          <>
            <dt>Connecteurs</dt>
            <dd>
              <ul className="members">
                {members.map((m) => {
                  const on = m.present && (coreNodes[m.node]?.online ?? false)
                  return (
                    <li key={m.id}>
                      <span className="grow">
                        <strong>{m.node}</strong> {m.name && <span>{m.name}</span>} <code className="path">{m.id}</code>
                        <span className={`state ${on ? '' : 'off'}`}>{!m.present ? 'absent' : on ? 'en ligne' : 'hors ligne'}</span>
                        {m.present && (
                          <span className="sub">
                            Dernière réception : <SeenAgo ts={m.seen} />
                          </span>
                        )}
                        <span className="sub">{m.caps.length ? m.caps.map((c) => capLabel[c] ?? c).join(', ') : 'aucune capacité en propre'}</span>
                      </span>
                      <button
                        className="small"
                        title={m.id === d.id ? 'Séparer tous les appareils de cet objet' : 'Faire de cet appareil un objet à part'}
                        onClick={() => run(() => api.unlink(m.id))}
                      >
                        {m.id === d.id ? 'Tout dissocier' : 'Dissocier'}
                      </button>
                    </li>
                  )
                })}
              </ul>
            </dd>
          </>
        )}
        {d.mac && (
          <>
            <dt>Adresse MAC</dt>
            <dd>
              <code>{d.mac}</code>
            </dd>
          </>
        )}
        {(d.vendor || d.model) && (
          <>
            <dt>Modèle</dt>
            <dd>{[d.vendor, d.model].filter(Boolean).join(' · ')}</dd>
          </>
        )}
        <dt title="Le même appareil vu par un autre connecteur (domotique d'un côté, réseau de l'autre)">Associer à…</dt>
        <dd>
          <ObjectPicker value={undefined} filter={(o) => o.id !== d.id && !members.some((m) => m.id === o.id)} onChange={associate} />
        </dd>
      </dl>
      {msg && <p className="hint">{msg}</p>}
      {isCamera(d) && <CameraPanel d={d} />}
      {isWireGuardServer(d) && <WireGuardPanel d={d} />}
      <Controls d={d} />
      <h3>Données</h3>
      {!historyEnabled && <p className="hint">L’historique est réglable, mais rien n’est enregistré tant que le core n’est pas lancé avec <code>-influx-url</code>.</p>}
      <table className="attrs">
        <thead>
          <tr>
            <th>Donnée</th>
            <th>Valeur</th>
            <th title="Enregistrer chaque changement dans InfluxDB">Historiser</th>
            <th title="Tableau de bord">Favori</th>
          </tr>
        </thead>
        <tbody>
          <tr className="seen-row">
            <td>
              Dernière réception
              <code className="path" title="Date du dernier message reçu de l’objet par son connecteur, même sans changement de valeur">
                seen
              </code>
            </td>
            <td>
              <SeenAgo ts={d.seen} full />
            </td>
            <td />
            <td />
          </tr>
          {attrsOf(d).map((a) => {
            const h = history.has(histKey(d.id, a.path))
            return (
              <Fragment key={a.path}>
                <tr>
                  <td>
                    {h ? (
                      <button className="link" onClick={() => setOpen(open === a.path ? null : a.path)} title="Afficher l’historique">
                        {open === a.path ? '▾' : '▸'} {labelOf(a.path)}
                      </button>
                    ) : (
                      labelOf(a.path)
                    )}
                    <code className="path">{a.path}</code>
                  </td>
                  <td>{formatValue(a.value, a.decl, a.path)}</td>
                  <td>
                    <input type="checkbox" checked={h} onChange={(e) => toggleHistory(d.id, a.path, e.target.checked)} aria-label={`Historiser ${labelOf(a.path)}`} />
                  </td>
                  <td>
                    <button className={`star ${fav(a.path) ? 'on' : ''}`} onClick={() => (fav(a.path) ? removeFavourite(d.id, a.path) : addFavourite(d.id, a.path))} aria-label="Favori">
                      {fav(a.path) ? '★' : '☆'}
                    </button>
                  </td>
                </tr>
                {open === a.path && h && (
                  <tr className="chart-row">
                    <td colSpan={4}>
                      <HistoryChart dev={d.id} attr={a.path} unit={a.decl?.unit} height={isNumeric(a) ? 180 : 110} />
                    </td>
                  </tr>
                )}
              </Fragment>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}
