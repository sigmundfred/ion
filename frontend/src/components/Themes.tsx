import { useEffect, useRef, useState } from 'react'
import { SYSTEM, applyVars, builtinThemes, isTheme, newThemeId, resolve, themeGroups, useTheme, type Theme } from '../theme'

const HEX = /^#[0-9a-f]{6}$/i

/** Small preview of a theme: its background, panels, accent and text. */
function Swatch({ t }: { t: Theme }) {
  const v = t.vars
  return (
    <span className="theme-swatch" style={{ background: v.bg, borderColor: v.line }}>
      <span style={{ background: v.nav }} />
      <span style={{ background: v.panel }}>
        <i style={{ background: v.text }} />
        <i style={{ background: v.muted }} />
      </span>
      <span style={{ background: v.accent }} />
    </span>
  )
}

function download(t: Theme) {
  const { builtin: _, ...rest } = t
  const blob = new Blob([JSON.stringify(rest, null, 2)], { type: 'application/json' })
  const a = document.createElement('a')
  a.href = URL.createObjectURL(blob)
  a.download = `theme-${t.name.replace(/[^\p{L}\p{N}]+/gu, '-').toLowerCase()}.json`
  a.click()
  URL.revokeObjectURL(a.href)
}

/** Edits a copy of a theme and previews it on the whole interface. */
function Editor({ initial, onDone }: { initial: Theme; onDone: () => void }) {
  const save = useTheme((s) => s.save)
  const setActive = useTheme((s) => s.setActive)
  const apply = useTheme((s) => s.apply)
  const [t, setT] = useState(initial)
  const [base] = useState(initial.vars)

  useEffect(() => applyVars(t), [t])
  // Leaving without saving puts the active theme back.
  const saved = useRef(false)
  useEffect(() => () => void (saved.current || apply()), [apply])

  const set = (k: string, val: string) => setT((x) => ({ ...x, vars: { ...x.vars, [k]: val } }))
  return (
    <div className="theme-editor">
      <div className="theme-head">
        <label>
          Nom
          <input value={t.name} onChange={(e) => setT({ ...t, name: e.target.value })} />
        </label>
        <label>
          Famille
          <select value={t.scheme} onChange={(e) => setT({ ...t, scheme: e.target.value as Theme['scheme'] })}>
            <option value="dark">sombre</option>
            <option value="light">claire</option>
          </select>
        </label>
      </div>
      <p className="hint">L’interface montre le thème pendant que vous le modifiez. La famille règle les contrôles natifs du navigateur (barres de défilement, listes).</p>
      <div className="theme-vars">
        {themeGroups.map((g) => (
          <section key={g.title}>
            <h3>{g.title}</h3>
            {g.vars.map(([k, label]) => {
              const val = t.vars[k] ?? ''
              return (
                <div className="theme-var" key={k}>
                  {HEX.test(val) ? (
                    <input type="color" value={val} onChange={(e) => set(k, e.target.value)} title={label} />
                  ) : (
                    <span className="theme-chip" style={{ background: val }} />
                  )}
                  <span className="theme-label">{label}</span>
                  <input className="theme-code" value={val} spellCheck={false} onChange={(e) => set(k, e.target.value.trim())} />
                  <button className="small" disabled={val === base[k]} onClick={() => set(k, base[k])} title="Revenir à la valeur de départ">
                    ↺
                  </button>
                </div>
              )
            })}
          </section>
        ))}
      </div>
      <div className="actions">
        <button onClick={onDone}>Annuler</button>
        <button
          className="primary"
          disabled={!t.name.trim()}
          onClick={() => {
            saved.current = true
            save({ ...t, name: t.name.trim() })
            setActive(t.id)
            onDone()
          }}
        >
          Enregistrer et appliquer
        </button>
      </div>
    </div>
  )
}

/** Theme picker of the settings window: built-in and user themes. */
export default function Themes({ onEditing }: { onEditing: (on: boolean) => void }) {
  const { active, custom, setActive, remove, save } = useTheme()
  const [editing, setEditing] = useState<Theme | null>(null)
  const [error, setError] = useState('')
  const file = useRef<HTMLInputElement>(null)

  const edit = (t: Theme | null) => {
    setEditing(t)
    onEditing(!!t)
  }
  const copyOf = (t: Theme): Theme => ({ id: newThemeId(t.name), name: `${t.name} (copie)`, scheme: t.scheme, vars: { ...resolve(t.id, custom).vars } })

  if (editing) return <Editor initial={editing} onDone={() => edit(null)} />

  const all = [...builtinThemes, ...custom.map((c) => resolve(c.id, custom))]
  return (
    <div className="themes">
      <ul className="theme-list">
        <li className={active === SYSTEM ? 'active' : ''}>
          <button className="theme-pick" onClick={() => setActive(SYSTEM)}>
            <span className="theme-swatch duo">
              <Swatch t={builtinThemes[1]} />
              <Swatch t={builtinThemes[0]} />
            </span>
            <span>
              Système
              <small className="muted">clair ou sombre selon l’ordinateur</small>
            </span>
          </button>
        </li>
        {all.map((t) => (
          <li key={t.id} className={active === t.id ? 'active' : ''}>
            <button className="theme-pick" onClick={() => setActive(t.id)}>
              <Swatch t={t} />
              <span>
                {t.name}
                <small className="muted">{t.builtin ? 'fourni' : 'personnalisé'}</small>
              </span>
            </button>
            <span className="theme-tools">
              {!t.builtin && (
                <button className="small" onClick={() => edit(custom.find((c) => c.id === t.id)!)}>
                  Modifier
                </button>
              )}
              <button className="small" onClick={() => edit(copyOf(t))} title="Créer un thème à partir de celui-ci">
                Dupliquer
              </button>
              <button className="small" onClick={() => download(t)} title="Enregistrer le thème dans un fichier JSON">
                Exporter
              </button>
              {!t.builtin && (
                <button className="small danger" onClick={() => remove(t.id)}>
                  Supprimer
                </button>
              )}
            </span>
          </li>
        ))}
      </ul>
      <div className="actions left">
        <button onClick={() => edit(copyOf(resolve(active, custom)))}>Nouveau thème à partir de l’actuel</button>
        <button onClick={() => file.current?.click()}>Importer un thème…</button>
        <input
          ref={file}
          type="file"
          accept="application/json,.json"
          hidden
          onChange={async (e) => {
            const f = e.target.files?.[0]
            e.target.value = ''
            if (!f) return
            try {
              const t = JSON.parse(await f.text())
              if (!isTheme(t)) throw new Error()
              // A new id, so an import never replaces a theme already there.
              const imported = { id: newThemeId(t.name), name: t.name, scheme: t.scheme, vars: t.vars }
              save(imported)
              setActive(imported.id)
              setError('')
            } catch {
              setError('Ce fichier n’est pas un thème Ion.')
            }
          }}
        />
      </div>
      {error && <p className="hint error">{error}</p>}
    </div>
  )
}
