import { useState } from 'react'
import { api, type Device } from '../api'

/** Quick controls for the commands a device understands. */
export default function Controls({ d, compact = false }: { d: Device; compact?: boolean }) {
  const [err, setErr] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const s = d.state ?? {}
  const caps = d.caps ?? {}

  const send = async (cmd: string, args: Record<string, unknown> = {}) => {
    setBusy(true)
    setErr(null)
    try {
      await api.action(d.id, cmd, args)
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className={`controls ${compact ? 'compact' : ''}`} onPointerDown={(e) => e.stopPropagation()}>
      {caps.onoff?.cmds && (
        <button
          className={`switch ${s['onoff.on'] ? 'on' : ''}`}
          disabled={busy}
          aria-pressed={!!s['onoff.on']}
          title={s['onoff.on'] ? 'Éteindre' : 'Allumer'}
          onClick={() => send(s['onoff.on'] ? 'onoff.off' : 'onoff.on')}
        >
          <span />
        </button>
      )}
      {caps.level?.cmds?.set && <LevelSlider value={Number(s['level.value'] ?? 0)} onCommit={(v) => send('level.set', { value: v })} />}
      {caps.cover?.cmds && (
        <span className="btn-group">
          <button className="small" disabled={busy} onClick={() => send('cover.open')} title="Ouvrir">▲</button>
          <button className="small" disabled={busy} onClick={() => send('cover.stop')} title="Arrêter">■</button>
          <button className="small" disabled={busy} onClick={() => send('cover.close')} title="Fermer">▼</button>
        </span>
      )}
      {caps.lock?.cmds && (
        <button className="small" disabled={busy} onClick={() => send(s['lock.locked'] ? 'lock.unlock' : 'lock.lock')}>
          {s['lock.locked'] ? 'Déverrouiller' : 'Verrouiller'}
        </button>
      )}
      {caps.thermostat?.cmds?.set && (
        <span className="btn-group">
          <button className="small" disabled={busy} onClick={() => send('thermostat.set', { target: Number(s['thermostat.target'] ?? 19) - 0.5 })}>−</button>
          <span className="target">{s['thermostat.target'] !== undefined ? `${s['thermostat.target']} °C` : '–'}</span>
          <button className="small" disabled={busy} onClick={() => send('thermostat.set', { target: Number(s['thermostat.target'] ?? 19) + 0.5 })}>+</button>
        </span>
      )}
      {caps.media?.cmds && (
        <span className="btn-group" title={[s['media.artist'], s['media.title']].filter(Boolean).join(' – ')}>
          <button className="small" disabled={busy} onClick={() => send('media.previous')} title="Précédent">⏮</button>
          <button className="small" disabled={busy} onClick={() => send('media.toggle')} title={s['media.state'] === 'playing' ? 'Pause' : 'Lecture'}>
            {s['media.state'] === 'playing' ? '⏸' : '▶'}
          </button>
          <button className="small" disabled={busy} onClick={() => send('media.next')} title="Suivant">⏭</button>
        </span>
      )}
      {caps.volume?.cmds?.set && (
        <LevelSlider title="Volume" value={Number(s['volume.value'] ?? 0)} onCommit={(v) => send('volume.set', { value: v })} />
      )}
      {err && (
        <span className="ctl-error" title={err}>
          ⚠ {compact ? 'échec' : err}
        </span>
      )}
    </div>
  )
}

function LevelSlider({ value, onCommit, title = 'Niveau' }: { value: number; onCommit: (v: number) => void; title?: string }) {
  const [local, setLocal] = useState<number | null>(null) // while the user moves the slider
  const v = local ?? value
  return (
    <label className="level" title={title}>
      <input
        type="range"
        min={0}
        max={100}
        value={v}
        onChange={(e) => setLocal(Number(e.target.value))}
        onPointerUp={() => {
          onCommit(v)
          setLocal(null)
        }}
        onKeyUp={(e) => {
          if (!e.key.startsWith('Arrow')) return
          onCommit(v)
          setLocal(null)
        }}
      />
      <span>{v} %</span>
    </label>
  )
}
