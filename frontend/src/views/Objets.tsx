import { useEffect, useMemo, useState } from 'react'
import { api, type LinkSuggestion } from '../api'
import { useStore } from '../store'
import { useHome } from '../home'
import { deviceIcon, formatValue, mainAttr, attrsOf, kindOf, NO_ROOM, isOnline, nodesOf, objectOf } from '../devices'
import DeviceDetail from '../components/DeviceDetail'
import MultiSelect from '../components/MultiSelect'
import { SeenAgo } from '../components/Seen'

/** Every device, searchable, with its detail panel. */
export default function Objets({ selected }: { selected?: string }) {
  const devices = useStore((s) => s.devices)
  const nodes = useStore((s) => s.coreNodes)
  const rooms = useHome((s) => s.rooms)
  const [q, setQ] = useState('')
  const [roomSel, setRoomSel] = useState<string[]>([])
  const [kindSel, setKindSel] = useState<string[]>([])

  // A device's connectors are the kinds their nodes announce ('' when unknown);
  // an object merged from several connectors has several.
  const kindOfDev = useMemo(() => {
    const m: Record<string, string[]> = {}
    for (const d of Object.values(devices)) m[d.id] = [...new Set(nodesOf(d).map((n) => nodes[n]?.kind ?? ''))]
    return m
  }, [devices, nodes])

  /** Connectors that have at least one device, with their device count. */
  const kindsPresent = useMemo(() => {
    const count = new Map<string, number>()
    for (const ks of Object.values(kindOfDev)) for (const k of ks) count.set(k, (count.get(k) ?? 0) + 1)
    return [...count]
      .map(([k, n]) => ({ k, n, kind: kindOf({ kind: k }) }))
      .sort((a, b) => a.kind[1].localeCompare(b.kind[1]))
      .map(({ k, n, kind }) => ({ value: k, count: n, label: kind.join(' ') }))
  }, [kindOfDev])

  /** Rooms of the house, then devices without a room; with their device count. */
  const roomChoices = useMemo(() => {
    const count = new Map<string, number>()
    for (const d of Object.values(devices)) count.set(d.room || '', (count.get(d.room || '') ?? 0) + 1)
    return [...rooms.map((r) => ({ value: r.name, label: r.name })), { value: '', label: NO_ROOM }].map((c) => ({ ...c, count: count.get(c.value) ?? 0 }))
  }, [devices, rooms])

  const list = useMemo(() => {
    const needle = q.trim().toLowerCase()
    return Object.values(devices)
      .filter((d) => roomSel.length === 0 || roomSel.includes(d.room || ''))
      .filter((d) => kindSel.length === 0 || kindOfDev[d.id].some((k) => kindSel.includes(k)))
      .filter((d) => !needle || [d.name, d.id, d.room, d.model, d.vendor, ...Object.keys(d.caps ?? {})].some((x) => x?.toLowerCase().includes(needle)))
      .sort((a, b) => (a.room || '~').localeCompare(b.room || '~') || (a.name || a.id).localeCompare(b.name || b.id))
  }, [devices, kindOfDev, q, roomSel, kindSel])

  // the id of a device merged into an object opens the object
  const current = selected ? objectOf(devices, selected) : undefined

  // devices that share a MAC address: proposed for merging, reloaded when the device list changes
  const [suggestions, setSuggestions] = useState<LinkSuggestion[]>([])
  const [sugError, setSugError] = useState<string | null>(null)
  const ids = Object.keys(devices).sort().join(' ')
  useEffect(() => {
    api.linkSuggestions().then(setSuggestions, () => setSuggestions([]))
  }, [ids])
  const answer = async (s: LinkSuggestion, same: boolean) => {
    try {
      if (same) {
        await api.link(s.obj, s.dev)
        setSuggestions(await api.linkSuggestions())
      } else setSuggestions(await api.dismissLink(s.obj, s.dev))
      setSugError(null)
    } catch (e) {
      setSugError(e instanceof Error ? e.message : String(e))
    }
  }

  return (
    <div className="split">
      <aside className="list-pane">
        <div className="filters">
          <input type="search" placeholder="Rechercher (nom, pièce, capacité…)" value={q} onChange={(e) => setQ(e.target.value)} />
          <MultiSelect label="Pièces" all="Toutes les pièces" plural="pièces" choices={roomChoices} selected={roomSel} onChange={setRoomSel} />
          <MultiSelect label="Connecteurs" all="Tous les connecteurs" plural="connecteurs" choices={kindsPresent} selected={kindSel} onChange={setKindSel} />
        </div>
        {suggestions.length > 0 && (
          <div className="suggestions">
            <p>
              <strong>Même appareil ?</strong> Ces objets ont la même adresse MAC : ce sont sans doute les vues de plusieurs connecteurs sur un seul appareil.
            </p>
            {suggestions.map((s) => (
              <div key={s.obj + ' ' + s.dev} className="suggestion">
                <span className="grow">
                  <a href={`#/objets/${encodeURIComponent(s.obj)}`}>{s.obj_name || s.obj}</a> <code>{s.obj.split('.')[0]}</code>
                  {' et '}
                  <a href={`#/objets/${encodeURIComponent(s.dev)}`}>{s.dev_name || s.dev}</a> <code>{s.dev.split('.')[0]}</code>
                  <span className="sub">{s.mac}</span>
                </span>
                <button className="small primary" onClick={() => answer(s, true)} title={`Réunir en un seul objet, « ${s.obj_name || s.obj} »`}>
                  Fusionner
                </button>
                <button className="small" onClick={() => answer(s, false)} title="Ne plus proposer">
                  Non
                </button>
              </div>
            ))}
            {sugError && <p className="hint">{sugError}</p>}
          </div>
        )}
        <p className="hint">{list.length} objet{list.length > 1 ? 's' : ''}</p>
        <ul className="dev-list">
          {list.map((d) => {
            const m = mainAttr(d)
            const a = attrsOf(d).find((x) => x.path === m)
            const online = isOnline(d, nodes)
            return (
              <li key={d.id} className={d.id === current?.id ? 'active' : ''}>
                <a href={`#/objets/${encodeURIComponent(d.id)}`}>
                  <span className="icon">{deviceIcon(d)}</span>
                  <span className="grow">
                    <span className="title">{d.name || d.id}</span>
                    <span className="sub">
                      {d.room || NO_ROOM}
                      {d.seen ? (
                        <>
                          {' · '}
                          <SeenAgo ts={d.seen} />
                        </>
                      ) : null}
                    </span>
                  </span>
                  <span className={`val ${online ? '' : 'off'}`}>{online ? (a ? formatValue(a.value, a.decl, a.path) : '') : 'hors ligne'}</span>
                </a>
              </li>
            )
          })}
        </ul>
        {Object.keys(devices).length === 0 && <p className="hint">Aucun objet. Lancez un connecteur (par exemple ion-sim) ou appairez un appareil.</p>}
      </aside>
      <section className="detail-pane">{current ? <DeviceDetail key={current.id} d={current} /> : <p className="hint center">Choisissez un objet dans la liste.</p>}</section>
    </div>
  )
}
