import { useState } from 'react'
import { useStore } from '../store'
import Settings, { type SettingsTab } from './Settings'

export type View = 'dashboard' | 'maison' | 'objets' | 'automatisations' | 'connecteurs'

const tabs: [View, string][] = [
  ['dashboard', 'Tableau de bord'],
  ['maison', 'Maison'],
  ['objets', 'Objets'],
  ['automatisations', 'Automatisations'],
  ['connecteurs', 'Connecteurs'],
]

export default function Nav({ view }: { view: View }) {
  const connected = useStore((s) => s.connected)
  const [settings, setSettings] = useState<SettingsTab | null>(null)
  return (
    <nav className="nav">
      <span className="brand">Ion</span>
      {tabs.map(([v, label]) => (
        <a key={v} href={`#/${v}`} className={view === v ? 'active' : ''}>
          {label}
        </a>
      ))}
      <button className="theme-btn" onClick={() => setSettings('apparence')} title="Apparence : choisir ou créer un thème">
        <svg width="14" height="14" viewBox="0 0 16 16" aria-hidden="true">
          <circle cx="8" cy="8" r="6.5" fill="none" stroke="currentColor" strokeWidth="1.5" />
          <path d="M8 1.5a6.5 6.5 0 0 1 0 13z" fill="currentColor" />
        </svg>
      </button>
      <button className={`conn ${connected ? 'ok' : 'ko'}`} onClick={() => setSettings('connexion')} title="Connexion au core">
        {connected ? 'core connecté' : 'core injoignable'}
      </button>
      {settings && <Settings tab={settings} onClose={() => setSettings(null)} />}
    </nav>
  )
}
