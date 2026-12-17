import { useEffect, useMemo, useState } from 'react'
import { api, type NodeInfo, type ServiceInfo } from '../api'
import { useStore } from '../store'
import { deviceIcon, kindOf, nodesOf } from '../devices'

// The Zigbee dongle counts in whole minutes, 4 at most.
const durations = [1, 2, 4]

function time(iso?: string) {
  if (!iso) return ''
  const d = new Date(iso)
  const sameDay = d.toDateString() === new Date().toDateString()
  return sameDay ? d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) : d.toLocaleString([], { dateStyle: 'short', timeStyle: 'short' })
}

function mmss(ms: number) {
  const s = Math.max(0, Math.ceil(ms / 1000))
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
}

/** Ticks every second while `active`. */
function useNow(active: boolean) {
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    if (!active) return
    const t = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(t)
  }, [active])
  return now
}

/** Kind announced by the connector a service runs, for a service never seen online. */
const serviceKind: Record<string, string> = { agent: 'host' }

/**
 * Connectors the core can start (its own machine), refreshed when one starts,
 * stops or crashes, or when a node comes or goes.
 */
function useServices() {
  const [services, setServices] = useState<Record<string, ServiceInfo>>({})
  const last = useStore((s) => s.events[0])
  const refresh = () =>
    api
      .services()
      .then((l) => setServices(Object.fromEntries(l.map((s) => [s.node, s]))))
      .catch(() => {})
  useEffect(() => {
    if (!last || last.type.startsWith('service.') || last.type.startsWith('node.')) refresh()
  }, [last])
  return [services, refresh] as const
}

/** Known connectors (nodes), their connection state, and network opening for those that pair. */
export default function Connecteurs() {
  const known = useStore((s) => s.coreNodes)
  const devices = useStore((s) => s.devices)
  const [services, refreshServices] = useServices()
  // Nodes seen by the core, plus the local connectors that never connected.
  const nodes = useMemo(() => {
    const all: Record<string, NodeInfo> = { ...known }
    for (const s of Object.values(services)) all[s.node] ??= { id: s.node, online: false, kind: serviceKind[s.name] ?? s.name }
    return all
  }, [known, services])
  const list = useMemo(
    () => Object.values(nodes).sort((a, b) => Number(b.online) - Number(a.online) || (a.kind ?? '').localeCompare(b.kind ?? '') || a.id.localeCompare(b.id)),
    [nodes],
  )
  const count = useMemo(() => {
    const m: Record<string, number> = {}
    for (const d of Object.values(devices)) for (const n of nodesOf(d)) m[n] = (m[n] ?? 0) + 1
    return m
  }, [devices])
  const online = list.filter((n) => n.online).length

  return (
    <div className="page">
      <header className="page-head">
        <h1>Connecteurs</h1>
        <span className="hint">
          {online} en ligne sur {list.length}
        </span>
      </header>
      {list.length === 0 && <p className="hint">Aucun connecteur ne s’est encore présenté au core. Lancez-en un (par exemple ion-sim) ou branchez le dongle Zigbee.</p>}
      <div className="cards connectors">
        {list.map((n) => (
          <ConnectorCard key={n.id} n={n} devices={count[n.id] ?? 0} svc={services[n.id]} refresh={refreshServices} />
        ))}
      </div>
    </div>
  )
}

function ConnectorCard({ n, devices, svc, refresh }: { n: NodeInfo; devices: number; svc?: ServiceInfo; refresh: () => void }) {
  const [icon, label] = kindOf(n)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [minutes, setMinutes] = useState(durations[0])
  const canPair = n.features?.includes('pairing') ?? false
  const until = n.pairing_until ? Date.parse(n.pairing_until) : 0
  const now = useNow(until > 0)
  const open = until > now
  const zigbee = n.kind === 'zigbee'
  const zwave = n.kind === 'zwave'

  const run = async (f: () => Promise<unknown>) => {
    setBusy(true)
    setError('')
    try {
      await f()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }
  const pair = (ms: number) =>
    run(async () => {
      const node = await api.pair(n.id, ms)
      useStore.setState((s) => ({ coreNodes: { ...s.coreNodes, [node.id]: node } }))
    })

  return (
    <div className={`card connector ${n.online ? '' : 'offline'}`}>
      <div className="card-head">
        <span className="icon">{icon}</span>
        <span className="title" title={n.id}>
          {n.id}
        </span>
        <span className={`state-pill ${n.online ? 'ok' : 'ko'}`}>{n.online ? 'connecté' : 'déconnecté'}</span>
      </div>
      <div className="sub">
        <span>{label}</span>
        {n.version && <span>v{n.version}</span>}
        {n.host?.os && (
          <span>
            {n.host.os}
            {n.host.arch ? `/${n.host.arch}` : ''}
          </span>
        )}
      </div>
      <div className="sub">
        <a href="#/objets">
          {devices} objet{devices > 1 ? 's' : ''}
        </a>
        {!n.online && n.last_seen && <span>depuis {time(n.last_seen)}</span>}
      </div>

      {canPair && (open ? <PairingOpen n={n} until={until} now={now} busy={busy} onClose={() => pair(0)} /> : (
        <div className="pairing">
          <select value={minutes} onChange={(e) => setMinutes(Number(e.target.value))} disabled={!n.online || busy} aria-label="Durée">
            {durations.map((m) => (
              <option key={m} value={m}>
                {m} min
              </option>
            ))}
          </select>
          <button className="primary" disabled={!n.online || busy} onClick={() => pair(minutes * 60000)}>
            {zigbee ? 'Ouvrir le réseau' : zwave ? 'Inclure' : 'Lancer l’appairage'}
          </button>
        </div>
      ))}

      {n.kind === 'meteo' && <AddPlace n={n} busy={busy} run={run} />}

      {n.kind === 'camera' && <AddCamera n={n} busy={busy} run={run} />}

      {zwave && <ZWaveController n={n} minutes={minutes} />}

      <div className="card-actions">
        <RunControls n={n} svc={svc} busy={busy} run={(f) => run(async () => (await f(), refresh()))} />
        <button className="small" disabled={!n.online || busy} onClick={() => run(() => api.sync(n.id))} title="Demande au connecteur de republier ses objets et leur état">
          Resynchroniser
        </button>
      </div>
      {svc && <ServiceState svc={svc} online={n.online} />}
      {error && <div className="ctl-error">{error}</div>}
    </div>
  )
}

/**
 * Start / stop / restart. A connector of the core's machine (svc) is a child
 * process of the core; any other one can only be stopped (protocol message),
 * then started again on its own machine.
 */
function RunControls({ n, svc, busy, run }: { n: NodeInfo; svc?: ServiceInfo; busy: boolean; run: (f: () => Promise<unknown>) => Promise<void> }) {
  const [confirm, setConfirm] = useState(false)
  useEffect(() => {
    if (!confirm) return
    const t = setTimeout(() => setConfirm(false), 4000)
    return () => clearTimeout(t)
  }, [confirm])
  const owned = svc && (svc.state === 'running' || svc.state === 'restarting' || svc.state === 'stopping')
  const canStop = owned || (n.online && (n.features?.includes('stop') ?? false))
  const stop = () => {
    // Away from the core's machine nothing can start it again: ask once more.
    if (!svc && !confirm) return setConfirm(true)
    setConfirm(false)
    return run(() => api.stopNode(n.id))
  }

  if (svc) {
    if (owned)
      return (
        <>
          <button className="small" disabled={busy || svc.state === 'stopping'} onClick={stop} title="Arrête ce connecteur (lancé par le core)">
            {svc.state === 'stopping' ? 'Arrêt…' : 'Arrêter'}
          </button>
          <button className="small" disabled={busy || svc.state === 'stopping'} onClick={() => run(() => api.restartNode(n.id))} title="Arrête puis relance ce connecteur">
            Redémarrer
          </button>
        </>
      )
    if (n.online)
      return (
        <>
          <button className="small" disabled={busy || !canStop} onClick={() => run(() => api.stopNode(n.id))} title="Lancé hors du core (dev.sh) : lui demande de s’arrêter">
            Arrêter
          </button>
          <button className="small" disabled={busy || !canStop} onClick={() => run(() => api.restartNode(n.id))} title="Arrête l’instance lancée hors du core (dev.sh) et la relance depuis le core, qui la gère ensuite">
            Relancer depuis le core
          </button>
        </>
      )
    return (
      <button className="small primary" disabled={busy} onClick={() => run(() => api.startNode(n.id))} title={`Lance ${svc.bin} sur la machine du core`}>
        Démarrer
      </button>
    )
  }
  if (canStop)
    return (
      <button className={`small ${confirm ? 'danger' : ''}`} disabled={busy} onClick={stop} title="Demande au connecteur de s’arrêter. Il ne pourra être relancé que sur sa machine.">
        {confirm ? 'Confirmer l’arrêt' : 'Arrêter'}
      </button>
    )
  if (!n.online) return <span className="hint">À démarrer sur sa machine{n.host?.os ? ` (${n.host.os})` : ''}</span>
  return null
}

const stateLabel: Record<ServiceInfo['state'], string> = {
  running: 'lancé par le core',
  stopping: 'arrêt en cours',
  restarting: 'arrêté tout seul, relance automatique',
  failed: 'en échec, ne se relance plus',
  stopped: 'arrêté',
}

/** State of a connector run by the core, and its last output lines. */
function ServiceState({ svc, online }: { svc: ServiceInfo; online: boolean }) {
  const [logs, setLogs] = useState<string[] | null>(null)
  const show = () => (logs ? setLogs(null) : api.serviceLogs(svc.name).then((l) => setLogs(l.slice(-40)), () => setLogs([])))
  // Stopped and offline is the normal state of a connector never started: say nothing.
  const quiet = svc.state === 'stopped' && !svc.last_exit
  return (
    <>
      {!(quiet || (svc.state === 'stopped' && online)) && (
        <div className="sub">
          <span className={svc.state === 'failed' || svc.state === 'restarting' ? 'warn' : ''}>
            {stateLabel[svc.state]}
            {svc.state === 'running' && svc.since ? ` à ${time(svc.since)}` : ''}
            {svc.restarts > 0 ? ` · ${svc.restarts} relance${svc.restarts > 1 ? 's' : ''}` : ''}
          </span>
          {(svc.state === 'failed' || svc.state === 'restarting') && svc.last_exit && <span>({svc.last_exit})</span>}
          <a
            href="#/connecteurs"
            onClick={(e) => {
              e.preventDefault()
              show()
            }}
          >
            {logs ? 'masquer le journal' : 'journal'}
          </a>
        </div>
      )}
      {logs && <pre className="service-logs">{logs.length ? logs.join('\n') : 'Rien d’écrit.'}</pre>}
    </>
  )
}

function PairingOpen({ n, until, now, busy, onClose }: { n: NodeInfo; until: number; now: number; busy: boolean; onClose: () => void }) {
  const events = useStore((s) => s.events)
  const devices = useStore((s) => s.devices)
  const since = n.pairing_since ? Date.parse(n.pairing_since) : 0
  const total = Math.max(1, until - since)
  const joined = useMemo(() => {
    const ids = new Set<string>()
    for (const e of events) if (e.type === 'device.added' && e.node === n.id && e.dev && e.ts >= since) ids.add(e.dev)
    return [...ids]
  }, [events, n.id, since])

  return (
    <div className="pairing open">
      <div className="pairing-head">
        <span className="pulse" />
        <span className="grow">
          {n.kind === 'zigbee' ? 'Réseau ouvert' : n.kind === 'zwave' ? 'Inclusion en cours' : 'Appairage en cours'} · {mmss(until - now)}
        </span>
        <button className="small" disabled={busy} onClick={onClose}>
          Fermer
        </button>
      </div>
      <div className="progress">
        <span style={{ width: `${(100 * Math.max(0, until - now)) / total}%` }} />
      </div>
      {joined.length === 0 ? (
        <p className="hint">
          {n.kind === 'zwave'
            ? 'Appuyez sur le bouton d’inclusion de l’appareil (souvent 3 appuis rapides, voir sa notice). Il apparaîtra ici.'
            : 'Mettez l’objet en mode appairage (souvent un appui long ou une remise à zéro). Il apparaîtra ici.'}
        </p>
      ) : (
        <ul className="joined">
          {joined.map((id) => {
            const d = devices[id]
            return (
              <li key={id}>
                <a href={`#/objets/${encodeURIComponent(id)}`}>
                  <span className="icon">{d ? deviceIcon(d) : '▣'}</span> {d?.name || id}
                </a>
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}

/** Weather connector: adds a place (a town, or "lat, lon"), which becomes an object. */
function AddPlace({ n, busy, run }: { n: NodeInfo; busy: boolean; run: (f: () => Promise<unknown>) => Promise<void> }) {
  const [name, setName] = useState('')
  const [where, setWhere] = useState('')
  const hub = useStore((s) => s.devices[`${n.id}.lieux`])
  const list = String(hub?.state?.['x-meteo.places.list'] ?? '')
  const add = () =>
    run(async () => {
      await api.action(`${n.id}.lieux`, 'x-meteo.places.add', where.trim() ? { name: name.trim(), where: where.trim() } : { name: name.trim() })
      setName('')
      setWhere('')
    })
  return (
    <form
      className="add-place"
      onSubmit={(e) => {
        e.preventDefault()
        if (name.trim()) add()
      }}
    >
      {list && <p className="hint">Lieux : {list}</p>}
      <input value={name} onChange={(e) => setName(e.target.value)} placeholder="Nom (ex. Maison)" aria-label="Nom du lieu" disabled={!n.online || busy} />
      <input value={where} onChange={(e) => setWhere(e.target.value)} placeholder="Commune ou « lat, lon » (défaut : le nom)" aria-label="Commune ou coordonnées" disabled={!n.online || busy} />
      <button className="primary" type="submit" disabled={!n.online || busy || !name.trim()}>
        Ajouter un lieu
      </button>
    </form>
  )
}

/** Camera connector: adds a camera by its RTSP URL or its ONVIF address; lists the ONVIF cameras found. */
function AddCamera({ n, busy, run }: { n: NodeInfo; busy: boolean; run: (f: () => Promise<unknown>) => Promise<void> }) {
  const [name, setName] = useState('')
  const [where, setWhere] = useState('')
  const [user, setUser] = useState('')
  const [password, setPassword] = useState('')
  const hub = useStore((s) => s.devices[`${n.id}.cameras`])
  const list = String(hub?.state?.['x-camera.cameras.list'] ?? '').split('\n').filter(Boolean)
  const found = String(hub?.state?.['x-camera.cameras.found'] ?? '').split('\n').filter(Boolean)
  const off = !n.online || busy
  const add = () =>
    run(async () => {
      const args: Record<string, string> = { name: name.trim(), url: where.trim() }
      if (user.trim()) args.user = user.trim()
      if (password) args.password = password
      await api.action(`${n.id}.cameras`, 'x-camera.cameras.add', args)
      setName('')
      setWhere('')
      setPassword('')
    })
  return (
    <form
      className="add-place"
      autoComplete="off"
      onSubmit={(e) => {
        e.preventDefault()
        if (name.trim() && where.trim()) add()
      }}
    >
      {list.length > 0 && <p className="hint">Caméras : {list.join(', ')}</p>}
      {found.length > 0 && (
        <div className="camera-found">
          <span className="hint">Trouvées (ONVIF) :</span>
          {found.map((f) => (
            <button key={f} type="button" className="small" disabled={off} onClick={() => setWhere(f.split(' ')[0])} title="Reprendre cette adresse">
              {f}
            </button>
          ))}
        </div>
      )}
      <input value={name} onChange={(e) => setName(e.target.value)} placeholder="Nom (ex. Entrée)" aria-label="Nom de la caméra" disabled={off} />
      <input value={where} onChange={(e) => setWhere(e.target.value)} placeholder="rtsp://… ou adresse ONVIF (ex. 192.168.1.30)" aria-label="Adresse de la caméra" disabled={off} />
      <input value={user} onChange={(e) => setUser(e.target.value)} placeholder="Utilisateur (si la caméra en demande un)" aria-label="Utilisateur" disabled={off} />
      <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder="Mot de passe" aria-label="Mot de passe" disabled={off} autoComplete="new-password" />
      <div className="camera-bar">
        <button className="primary" type="submit" disabled={off || !name.trim() || !where.trim()}>
          Ajouter la caméra
        </button>
        <button type="button" className="small" disabled={off} onClick={() => run(() => api.action(`${n.id}.cameras`, 'x-camera.cameras.discover', {}))} title="Chercher les caméras ONVIF du réseau local">
          Chercher
        </button>
      </div>
    </form>
  )
}

/**
 * Z-Wave extras, through the connector's controller device: the S2 PIN asked
 * during an inclusion, exclusion (the device's button removes it from the
 * network) and the outcome of the last one.
 */
function ZWaveController({ n, minutes }: { n: NodeInfo; minutes: number }) {
  const ctl = useStore((s) => s.devices[`${n.id}.controller`])
  const [pin, setPin] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const st = ctl?.state ?? {}
  const dsk = String(st['x-zwave.controller.dsk'] ?? '')
  const mode = String(st['x-zwave.controller.state'] ?? 'idle')
  const last = String(st['x-zwave.controller.last'] ?? '')
  const connected = st['x-zwave.controller.connected'] !== false
  const canExclude = n.features?.includes('exclusion') ?? false

  const send = async (cmd: string, args: Record<string, unknown> = {}) => {
    setBusy(true)
    setError('')
    try {
      await api.action(`${n.id}.controller`, `x-zwave.controller.${cmd}`, args)
      if (cmd === 'pin') setPin('')
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      {n.online && !connected && <div className="ctl-error">Z-Wave JS Server injoignable : voir docs/zwave.md.</div>}
      {dsk && (
        <form
          className="pairing open"
          onSubmit={(e) => {
            e.preventDefault()
            send('pin', { pin })
          }}
        >
          <span>
            Code PIN de l’appareil : les 5 premiers chiffres de la clé (DSK) imprimée sur l’étiquette, qui se termine par <code>{dsk}</code>.
          </span>
          <span className="pairing">
            <input value={pin} onChange={(e) => setPin(e.target.value.replace(/\D/g, '').slice(0, 5))} inputMode="numeric" placeholder="12345" aria-label="Code PIN" size={6} autoFocus />
            <button className="primary" disabled={busy || pin.length !== 5}>
              Valider
            </button>
          </span>
        </form>
      )}
      {mode === 'excluding' ? (
        <div className="pairing open">
          <div className="pairing-head">
            <span className="pulse" />
            <span className="grow">Exclusion en cours</span>
            <button className="small" disabled={busy} onClick={() => send('stop')}>
              Arrêter
            </button>
          </div>
          <p className="hint">Appuyez sur le bouton d’inclusion de l’appareil à retirer : il quittera le réseau.</p>
        </div>
      ) : (
        canExclude &&
        mode !== 'including' && (
          <div className="pairing">
            <button className="small" disabled={!n.online || !connected || busy} onClick={() => send('exclude', { seconds: minutes * 60 })} title="Retire du réseau l’appareil dont on appuie ensuite sur le bouton">
              Exclure un objet
            </button>
          </div>
        )
      )}
      {last && <p className="hint">Dernier événement : {last}</p>}
      {error && <div className="ctl-error">{error}</div>}
    </>
  )
}
