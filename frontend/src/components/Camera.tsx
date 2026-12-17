import { useEffect, useRef, useState } from 'react'
import { cameraUrl, type Device } from '../api'

// Camera video in the browser. The core relays the connector's fragmented
// MP4 (H.264/H.265 as the camera sends it, nothing transcoded); it is fed to a
// <video> with Media Source Extensions (ManagedMediaSource on iPhone/iPad).

type MS = typeof MediaSource
const MediaSourceImpl: MS | undefined =
  (globalThis as unknown as { ManagedMediaSource?: MS }).ManagedMediaSource ?? (globalThis as unknown as { MediaSource?: MS }).MediaSource

/** Delay behind the live edge after which the player jumps forward (s). */
const MAX_LAG = 1.5
/** Video kept behind the playing position (s). */
const KEEP = 10

/** Live view of a camera. It reconnects by itself while it is shown. */
export function LiveVideo({ d, className = '' }: { d: Device; className?: string }) {
  const ref = useRef<HTMLVideoElement>(null)
  const [state, setState] = useState<'loading' | 'playing' | 'error'>('loading')
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)

  useEffect(() => {
    const video = ref.current
    if (!video || !MediaSourceImpl) return
    const abort = new AbortController()
    let timer: ReturnType<typeof setTimeout> | undefined
    let objectUrl = ''
    const fail = (msg: string) => {
      if (abort.signal.aborted) return
      setState('error')
      setError(msg)
      timer = setTimeout(() => {
        setState('loading')
        setRetry((n) => n + 1)
      }, 5000)
    }
    ;(async () => {
      let res: Response
      try {
        res = await fetch(cameraUrl(d.id, 'live.mp4'), { signal: abort.signal })
      } catch (e) {
        return fail(abort.signal.aborted ? '' : `Core injoignable : ${e instanceof Error ? e.message : e}`)
      }
      if (!res.ok || !res.body) {
        const body = (await res.json().catch(() => ({}))) as { msg?: string }
        return fail(`Flux indisponible${body.msg ? ` : ${body.msg}` : ` (HTTP ${res.status})`}`)
      }
      const codec = res.headers.get('X-Codec') ?? ''
      const mime = `video/mp4; codecs="${codec}"`
      if (!codec || !MediaSourceImpl!.isTypeSupported(mime)) {
        abort.abort()
        return fail(codec.startsWith('hvc1') ? 'Flux H.265 : ce navigateur ne sait pas le décoder (essayez Safari, ou le flux secondaire H.264 de la caméra).' : `Codec non pris en charge : ${codec || 'inconnu'}`)
      }
      const ms = new MediaSourceImpl!()
      video.disableRemotePlayback = true // needed by ManagedMediaSource
      objectUrl = URL.createObjectURL(ms)
      video.src = objectUrl
      await new Promise<void>((ok) => ms.addEventListener('sourceopen', () => ok(), { once: true }))
      const sb = ms.addSourceBuffer(mime)
      sb.mode = 'segments'
      const queue: Uint8Array[] = []
      const pump = () => {
        if (sb.updating || abort.signal.aborted) return
        const b = video.buffered
        if (b.length && video.currentTime - b.start(0) > KEEP + 5) {
          sb.remove(b.start(0), video.currentTime - KEEP)
          return
        }
        if (!queue.length) return
        const n = queue.reduce((s, c) => s + c.length, 0)
        const chunk = new Uint8Array(n)
        let o = 0
        for (const c of queue.splice(0)) {
          chunk.set(c, o)
          o += c.length
        }
        try {
          sb.appendBuffer(chunk)
        } catch (e) {
          abort.abort()
          fail(`Lecture interrompue : ${e instanceof Error ? e.message : e}`)
        }
      }
      sb.addEventListener('updateend', () => {
        const b = video.buffered
        if (b.length) {
          const end = b.end(b.length - 1)
          if (video.currentTime < b.start(0) || end - video.currentTime > MAX_LAG) video.currentTime = Math.max(b.start(b.length - 1), end - 0.3)
        }
        if (video.paused) video.play().catch(() => {})
        pump()
      })
      video.addEventListener('playing', () => setState('playing'), { once: true })
      const reader = res.body.getReader()
      try {
        for (;;) {
          const { done, value } = await reader.read()
          if (done) break
          queue.push(value)
          pump()
        }
        fail('Flux terminé, reconnexion…')
      } catch {
        fail(abort.signal.aborted ? '' : 'Flux coupé, reconnexion…')
      }
    })()
    return () => {
      abort.abort()
      if (timer) clearTimeout(timer)
      video.removeAttribute('src')
      video.load()
      if (objectUrl) URL.revokeObjectURL(objectUrl)
    }
  }, [d.id, retry])

  const msg = !MediaSourceImpl ? 'Ce navigateur ne lit pas les flux vidéo (Media Source Extensions absentes).' : state === 'loading' ? 'Connexion à la caméra…' : error
  return (
    <div className={`camera ${className}`}>
      <video ref={ref} muted playsInline autoPlay />
      {state !== 'playing' && <div className="camera-msg">{msg}</div>}
      {state === 'playing' && <span className="camera-live">● direct</span>}
    </div>
  )
}

/** Still image of a camera, refreshed every `every` seconds while the page is visible. */
export function Snapshot({ d, every = 15, className = '', onClick }: { d: Device; every?: number; className?: string; onClick?: () => void }) {
  const [tick, setTick] = useState(0)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    const t = setInterval(() => document.visibilityState === 'visible' && setTick((n) => n + 1), every * 1000)
    return () => clearInterval(t)
  }, [every])
  const src = cameraUrl(d.id, 'snapshot.jpg')
  return (
    <div className={`camera ${className}`} onClick={onClick}>
      {!failed && <img src={`${src}${src.includes('?') ? '&' : '?'}t=${tick}`} alt={d.name ?? d.id} onError={() => setFailed(true)} onLoad={() => setFailed(false)} />}
      {failed && <div className="camera-msg">Pas d’instantané{d.state?.['camera.online'] === false ? ' : caméra injoignable' : ''}</div>}
    </div>
  )
}

/** Dashboard and room tile of a camera: the still image, or the live view once asked. */
export function CameraTile({ d, onOpen, showRoom }: { d: Device; onOpen?: () => void; showRoom?: boolean }) {
  const [live, setLive] = useState(false)
  const online = d.state?.['camera.online'] !== false
  const hasSnap = d.state?.['camera.snapshot'] === true
  return (
    <div className={`card camera-card ${online ? '' : 'offline'}`}>
      <div className="card-head">
        <span className="icon">◙</span>
        <button className="link title" onClick={onOpen} title="Détails">
          {d.name || d.id}
        </button>
        {showRoom && d.room && <span className="sub">{d.room}</span>}
        {!online && <span className="badge">injoignable</span>}
        <button className={`small ${live ? 'primary' : ''}`} onPointerDown={(e) => e.stopPropagation()} onClick={() => setLive(!live)} title={live ? 'Revenir à l’instantané' : 'Voir en direct'}>
          {live ? '■' : '▶'}
        </button>
      </div>
      {live || !hasSnap ? (
        live ? <LiveVideo d={d} /> : <div className="camera"><div className="camera-msg">▶ pour voir en direct</div></div>
      ) : (
        <Snapshot d={d} onClick={() => setLive(true)} />
      )}
    </div>
  )
}

/** Block of the object page: live view, still image, stream details. */
export function CameraPanel({ d }: { d: Device }) {
  const [live, setLive] = useState(true)
  const st = d.state ?? {}
  const size = st['camera.width'] ? `${st['camera.width']}×${st['camera.height']}` : ''
  const codec = String(st['camera.codec'] ?? '')
  return (
    <section className="camera-panel">
      {live ? <LiveVideo d={d} className="large" /> : <Snapshot d={d} every={5} className="large" />}
      <div className="camera-bar">
        <button className="small" onClick={() => setLive(!live)}>
          {live ? 'Instantané' : 'Direct'}
        </button>
        {st['camera.snapshot'] === true && (
          <button className="small" onClick={() => window.open(cameraUrl(d.id, 'snapshot.jpg'), '_blank', 'noopener')}>
            Ouvrir l’image
          </button>
        )}
        <span className="sub">
          {[codec.startsWith('hvc1') ? 'H.265' : codec ? 'H.264' : '', size, st['camera.viewers'] ? `${st['camera.viewers']} spectateur(s)` : ''].filter(Boolean).join(' · ')}
        </span>
      </div>
    </section>
  )
}
