import { useEffect, useState } from 'react'
import './index.css'
import { subscribeEvents } from './api'
import { useStore } from './store'
import { useHome } from './home'
import Nav, { type View } from './components/Nav'
import Dashboard from './views/Dashboard'
import Maison from './views/Maison'
import Objets from './views/Objets'
import Automations from './views/Automations'
import Connecteurs from './views/Connecteurs'

const views: View[] = ['dashboard', 'maison', 'objets', 'automatisations', 'connecteurs']

function parseHash(): { view: View; arg?: string } {
  const [v, arg] = window.location.hash.replace(/^#\/?/, '').split('/')
  return { view: views.includes(v as View) ? (v as View) : 'dashboard', arg: arg ? decodeURIComponent(arg) : undefined }
}

export default function App() {
  const [route, setRoute] = useState(parseHash)
  const loadCatalog = useStore((s) => s.loadCatalog)
  const loadError = useStore((s) => s.loadError)
  const onEvent = useStore((s) => s.onEvent)
  const setConnected = useStore((s) => s.setConnected)
  const loadHome = useHome((s) => s.load)
  const loadRooms = useHome((s) => s.loadRooms)
  const homeError = useHome((s) => s.error)

  useEffect(() => {
    const on = () => setRoute(parseHash())
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [])

  useEffect(() => {
    loadCatalog()
    loadHome()
    return subscribeEvents(
      (e) => {
        onEvent(e)
        if (e.type.startsWith('device.') && e.type !== 'device.seen') loadRooms()
      },
      (ok) => {
        setConnected(ok)
        if (ok) {
          loadCatalog()
          loadHome()
        }
      },
    )
  }, [loadCatalog, loadHome, loadRooms, onEvent, setConnected])

  return (
    <div className="root">
      <Nav view={route.view} />
      {loadError && (
        <div className="banner">Impossible de joindre le core : {loadError}. Vérifiez l’adresse avec le bouton « core injoignable » en haut à droite.</div>
      )}
      {homeError && !loadError && <div className="banner">{homeError}</div>}
      <div className="view">
        {route.view === 'dashboard' && <Dashboard />}
        {route.view === 'maison' && <Maison />}
        {route.view === 'objets' && <Objets selected={route.arg} />}
        {route.view === 'automatisations' && <Automations />}
        {route.view === 'connecteurs' && <Connecteurs />}
      </div>
    </div>
  )
}
