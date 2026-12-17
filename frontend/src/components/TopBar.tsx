import { useStore } from '../store'

export default function TopBar() {
  const meta = useStore((s) => s.meta)
  const dirty = useStore((s) => s.dirty)
  const status = useStore((s) => s.status)
  const setMeta = useStore((s) => s.setMeta)
  const save = useStore((s) => s.save)
  const remove = useStore((s) => s.remove)

  return (
    <header className="topbar">
      {meta ? (
        <>
          <input className="name" value={meta.name} placeholder={meta.id} onChange={(e) => setMeta({ name: e.target.value })} />
          <span className="aid">{meta.id}</span>
          <label className="mode" title="Si le déclencheur arrive pendant une exécution">
            Si déjà en cours
            <select value={meta.mode} onChange={(e) => setMeta({ mode: e.target.value as 'single' })}>
              <option value="single">ignorer</option>
              <option value="restart">redémarrer</option>
              <option value="parallel">en parallèle</option>
            </select>
          </label>
          <label className="toggle">
            <input type="checkbox" checked={meta.enabled} onChange={(e) => setMeta({ enabled: e.target.checked })} />
            active
          </label>
          <button className="primary" disabled={!dirty} onClick={save}>
            Enregistrer
          </button>
          <button
            className="danger"
            onClick={() => window.confirm(`Supprimer « ${meta.name || meta.id} » ?`) && remove()}
          >
            Supprimer
          </button>
        </>
      ) : (
        <span className="muted">Choisissez ou créez une automatisation.</span>
      )}
      <span className="status">{status}</span>
    </header>
  )
}
