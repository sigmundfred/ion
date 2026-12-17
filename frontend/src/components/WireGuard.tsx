import { useMemo, useState } from 'react'
import { api, type Device } from '../api'
import { useStore } from '../store'

// Tunnels of a WireGuard server (connector ion-wireguard): live state of each
// tunnel, and create / delete / enable / disable. A new tunnel's client
// configuration and QR code are shown once, here only: the core never keeps
// or broadcasts them.

type Created = { name: string; ip: string; config: string; qr?: string; file?: string }

function ago(ms: number) {
  const s = Math.max(0, Math.round((Date.now() - ms) / 1000))
  if (s < 60) return `il y a ${s} s`
  if (s < 3600) return `il y a ${Math.round(s / 60)} min`
  if (s < 86400) return `il y a ${Math.round(s / 3600)} h`
  return new Date(ms).toLocaleString('fr-FR', { dateStyle: 'short', timeStyle: 'short' })
}

const mo = (v: unknown) => (typeof v === 'number' ? (v >= 1000 ? `${(v / 1000).toFixed(1)} Go` : `${v.toFixed(1)} Mo`) : '–')

export function WireGuardPanel({ d }: { d: Device }) {
  const devices = useStore((s) => s.devices)
  const [name, setName] = useState('')
  const [pub, setPub] = useState('')
  const [more, setMore] = useState(false)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState<string | null>(null)
  const [shown, setShown] = useState<Created | null>(null)
  const [confirm, setConfirm] = useState<string | null>(null)
  const s = d.state ?? {}
  const managing = !!d.caps['x-wireguard.peers']?.cmds?.create

  const tunnels = useMemo(() => {
    const nodes = new Set([d.node, ...(d.members ?? []).map((m) => m.node)])
    return Object.values(devices)
      .filter((x) => x.caps?.['x-wireguard.peer'] && (nodes.has(x.node) || (x.members ?? []).some((m) => nodes.has(m.node))))
      .map((x) => ({ dev: x, st: x.state ?? {} }))
      .sort((a, b) => Number(b.st['x-wireguard.peer.connected'] ?? false) - Number(a.st['x-wireguard.peer.connected'] ?? false) || String(a.st['x-wireguard.peer.name']).localeCompare(String(b.st['x-wireguard.peer.name'])))
  }, [devices, d])

  const run = async (cmd: string, args: Record<string, unknown>) => {
    setBusy(true)
    setErr(null)
    try {
      return await api.action(d.id, cmd, args)
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const create = async () => {
    const r = await run('x-wireguard.peers.create', pub.trim() ? { name: name.trim(), public_key: pub.trim() } : { name: name.trim() })
    if (r?.result) {
      setShown(r.result as unknown as Created)
      setName('')
      setPub('')
    }
  }
  const showConfig = async (n: string) => {
    const r = await run('x-wireguard.peers.config', { name: n })
    if (r?.result) setShown(r.result as unknown as Created)
  }
  const download = (c: Created) => {
    const url = URL.createObjectURL(new Blob([c.config], { type: 'text/plain' }))
    const a = document.createElement('a')
    a.href = url
    a.download = `${c.name}.conf`
    a.click()
    URL.revokeObjectURL(url)
  }

  return (
    <div className="wg-panel">
      <h3>Tunnels VPN</h3>
      <p className="hint">
        {s['x-wireguard.server.up'] === false ? (
          <span className="error">Interface {String(s['x-wireguard.server.interface'] ?? '')} illisible : {String(s['x-wireguard.server.error'] ?? '')}</span>
        ) : (
          <>
            {String(s['x-wireguard.server.connected'] ?? 0)} connexion(s) en cours sur {String(s['x-wireguard.server.tunnels'] ?? 0)} tunnel(s)
            {s['x-wireguard.server.endpoint'] ? <> · serveur <code>{String(s['x-wireguard.server.endpoint'])}</code></> : null}
          </>
        )}
      </p>
      <table className="attrs wg-table">
        <thead>
          <tr>
            <th>Tunnel</th>
            <th>Adresse</th>
            <th>État</th>
            <th>Dernière connexion</th>
            <th>Trafic (reçu / envoyé)</th>
            {managing && <th />}
          </tr>
        </thead>
        <tbody>
          {tunnels.length === 0 && (
            <tr>
              <td colSpan={managing ? 6 : 5} className="hint">Aucun tunnel.</td>
            </tr>
          )}
          {tunnels.map(({ dev, st }) => {
            const n = String(st['x-wireguard.peer.name'] ?? dev.name ?? dev.id)
            const on = st['x-wireguard.peer.connected'] === true
            const enabled = st['x-wireguard.peer.enabled'] !== false
            const managed = st['x-wireguard.peer.managed'] !== false
            const hs = st['x-wireguard.peer.handshake']
            return (
              <tr key={dev.id}>
                <td>
                  <a href={`#/objets/${encodeURIComponent(dev.id)}`}>{dev.name || n}</a>
                  {dev.name && dev.name !== n && <code className="path">{n}</code>}
                </td>
                <td>
                  <code>{String(st['x-wireguard.peer.ip'] ?? '')}</code>
                </td>
                <td>
                  <span className={`state ${on ? '' : 'off'}`}>{!enabled ? 'désactivé' : on ? 'connecté' : 'hors ligne'}</span>
                  {on && st['x-wireguard.peer.endpoint'] ? <span className="sub"> depuis {String(st['x-wireguard.peer.endpoint'])}</span> : null}
                </td>
                <td>{typeof hs === 'number' ? ago(hs) : 'jamais'}</td>
                <td>
                  {mo(st['x-wireguard.peer.rx'])} / {mo(st['x-wireguard.peer.tx'])}
                </td>
                {managing && (
                  <td>
                    {managed && (
                      <div className="wg-actions">
                        <button className="small" disabled={busy} onClick={() => showConfig(n)} title="Configuration et QR code du client, s'ils sont enregistrés">
                          Config
                        </button>
                        <button className="small" disabled={busy} onClick={() => run(enabled ? 'x-wireguard.peers.disable' : 'x-wireguard.peers.enable', { name: n })}>
                          {enabled ? 'Désactiver' : 'Activer'}
                        </button>
                        {confirm === n ? (
                          <button
                            className="small danger"
                            disabled={busy}
                            onClick={async () => {
                              setConfirm(null)
                              await run('x-wireguard.peers.delete', { name: n })
                            }}
                            onBlur={() => setConfirm(null)}
                            autoFocus
                          >
                            Confirmer la suppression
                          </button>
                        ) : (
                          <button className="small" disabled={busy} onClick={() => setConfirm(n)}>
                            Supprimer
                          </button>
                        )}
                      </div>
                    )}
                  </td>
                )}
              </tr>
            )
          })}
        </tbody>
      </table>
      {managing && (
        <form
          className="wg-new"
          onSubmit={(e) => {
            e.preventDefault()
            if (name.trim()) create()
          }}
        >
          <input value={name} onChange={(e) => setName(e.target.value.replace(/[^A-Za-z0-9]/g, ''))} placeholder="Nom du nouveau tunnel (ex. iphone)" maxLength={32} aria-label="Nom du tunnel" />
          <button type="submit" disabled={busy || !name.trim()}>
            Nouveau tunnel
          </button>
          <button type="button" className="link" onClick={() => setMore(!more)}>
            {more ? '▾' : '▸'} clé de l’appareil
          </button>
          {more && (
            <input
              className="wg-key"
              value={pub}
              onChange={(e) => setPub(e.target.value)}
              placeholder="Clé publique générée par l’appareil (facultatif : sinon Ion génère la paire de clés)"
              aria-label="Clé publique de l’appareil"
            />
          )}
        </form>
      )}
      {err && <p className="hint error">{err}</p>}
      {shown && (
        <div className="wg-created">
          <div className="camera-bar">
            <strong>Configuration de « {shown.name} »</strong> <code>{shown.ip}</code>
            <button className="small" onClick={() => download(shown)}>
              Télécharger .conf
            </button>
            <button className="small" onClick={() => navigator.clipboard?.writeText(shown.config)}>
              Copier
            </button>
            <button className="small" onClick={() => setShown(null)}>
              Fermer
            </button>
          </div>
          <p className="hint">Scannez le QR code avec l’application WireGuard du téléphone. Cette configuration contient la clé privée du client : fermez ce cadre une fois l’appareil configuré.</p>
          <div className="wg-conf">
            {shown.qr && <img src={shown.qr} alt={`QR code du tunnel ${shown.name}`} width={240} height={240} />}
            <pre>{shown.config}</pre>
          </div>
        </div>
      )}
    </div>
  )
}
