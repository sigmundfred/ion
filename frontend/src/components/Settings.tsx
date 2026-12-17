import { useState } from 'react'
import { loadSettings, saveSettings } from '../api'
import Themes from './Themes'

export type SettingsTab = 'connexion' | 'apparence'

export default function Settings({ onClose, tab: initialTab = 'connexion' }: { onClose: () => void; tab?: SettingsTab }) {
  const [s, setS] = useState(loadSettings())
  const [tab, setTab] = useState<SettingsTab>(initialTab)
  const [editing, setEditing] = useState(false)
  return (
    <div className="modal-bg" onClick={() => !editing && onClose()}>
      <div className={`modal ${tab === 'apparence' ? 'wide' : ''}`} onClick={(e) => e.stopPropagation()}>
        <div className="modal-tabs">
          <h2>{editing ? 'Modifier le thème' : 'Réglages'}</h2>
          {!editing && (
            <span className="seg">
              <button className={tab === 'connexion' ? 'on' : ''} onClick={() => setTab('connexion')}>
                Connexion au core
              </button>
              <button className={tab === 'apparence' ? 'on' : ''} onClick={() => setTab('apparence')}>
                Apparence
              </button>
            </span>
          )}
        </div>
        {tab === 'apparence' && (
          <>
            <Themes onEditing={setEditing} />
            {!editing && (
              <div className="actions">
                <button onClick={onClose}>Fermer</button>
              </div>
            )}
          </>
        )}
        {tab === 'connexion' && (
          <>
            <label>
              Adresse de l’API
              <input value={s.baseUrl} placeholder="vide = même origine (ou proxy de dev)" onChange={(e) => setS({ ...s, baseUrl: e.target.value })} />
            </label>
            <p className="hint">
              Exemple : <code>http://192.168.1.20:8080</code>. Le core doit autoriser cette page avec son option <code>-cors</code>.
            </p>
            <label>
              Jeton d’API
              <input type="password" value={s.token} placeholder="si le core est lancé avec -api-token" onChange={(e) => setS({ ...s, token: e.target.value })} />
            </label>
            <div className="actions">
              <button onClick={onClose}>Annuler</button>
              <button
                className="primary"
                onClick={() => {
                  saveSettings(s)
                  window.location.reload()
                }}
              >
                Enregistrer et recharger
              </button>
            </div>
          </>
        )}
      </div>
    </div>
  )
}
