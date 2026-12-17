import { useEffect, useState } from 'react'

/** Current time, refreshed every `every` ms so that relative dates move on. */
export function useNow(every = 15000) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), every)
    return () => clearInterval(t)
  }, [every])
  return now
}

/** "à l'instant", "il y a 3 min", "il y a 2 h", "il y a 4 j". */
export function formatAgo(ts: number, now: number) {
  const s = Math.max(0, Math.round((now - ts) / 1000))
  if (s < 10) return 'à l’instant'
  if (s < 60) return `il y a ${s} s`
  const m = Math.floor(s / 60)
  if (m < 60) return `il y a ${m} min`
  const h = Math.floor(m / 60)
  if (h < 48) return `il y a ${h} h`
  return `il y a ${Math.floor(h / 24)} j`
}

export function formatDate(ts: number) {
  return new Date(ts).toLocaleString('fr-FR', { dateStyle: 'short', timeStyle: 'medium' })
}

/** Last reception of a device: relative date, exact date on hover. */
export function SeenAgo({ ts, never = 'jamais', full = false }: { ts?: number; never?: string; full?: boolean }) {
  const now = useNow()
  if (!ts) return <span className="seen none" title="Aucun message reçu de cet objet depuis le démarrage du connecteur">{never}</span>
  return (
    <span className="seen" title={`Dernier message reçu le ${formatDate(ts)}`}>
      {formatAgo(ts, now)}
      {full && <span className="sub"> ({formatDate(ts)})</span>}
    </span>
  )
}
