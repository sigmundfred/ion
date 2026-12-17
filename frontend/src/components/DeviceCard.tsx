import type { Device } from '../api'
import { attrsOf, isCamera, deviceIcon, formatValue, isOnline, labelOf, mainAttr } from '../devices'
import { histKey, useHome } from '../home'
import { useStore } from '../store'
import { CameraTile } from './Camera'
import Controls from './Controls'
import { HistoryChart } from './Chart'

/** Tile of a device: name, room, main value and quick controls. */
export function DeviceCard({ d, onOpen, showRoom = true }: { d: Device; onOpen?: () => void; showRoom?: boolean }) {
  if (isCamera(d)) return <CameraTile d={d} onOpen={onOpen} showRoom={showRoom} />
  return <PlainCard d={d} onOpen={onOpen} showRoom={showRoom} />
}

function PlainCard({ d, onOpen, showRoom }: { d: Device; onOpen?: () => void; showRoom: boolean }) {
  const online = useStore((s) => isOnline(d, s.coreNodes))
  const main = mainAttr(d)
  const info = attrsOf(d).find((a) => a.path === main)
  const secondary = attrsOf(d)
    .filter((a) => a.path !== main && a.value !== undefined && !a.cap.startsWith('link') && a.path !== 'level.value')
    .slice(0, 2)
  return (
    <div className={`card device ${online ? '' : 'offline'}`}>
      <div className="card-head">
        <span className="icon">{deviceIcon(d)}</span>
        <button className="link title" onClick={onOpen} title="Détails">
          {d.name || d.id}
        </button>
        {!online && <span className="badge">hors ligne</span>}
      </div>
      {showRoom && d.room && <div className="sub">{d.room}</div>}
      {info && (
        <div className="big" title={labelOf(info.path)}>
          {formatValue(info.value, info.decl, info.path)}
        </div>
      )}
      {secondary.length > 0 && (
        <div className="sub">
          {secondary.map((a) => (
            <span key={a.path}>
              {labelOf(a.path)} {formatValue(a.value, a.decl, a.path)}
            </span>
          ))}
        </div>
      )}
      <Controls d={d} compact />
    </div>
  )
}

/** Tile of one attribute, with its history when it is recorded. */
export function AttrCard({ d, attr, height, onOpen }: { d: Device; attr: string; height: number; onOpen?: () => void }) {
  const historised = useHome((s) => s.history.has(histKey(d.id, attr)))
  const info = attrsOf(d).find((a) => a.path === attr)
  return (
    <div className="card attr">
      <div className="card-head">
        <button className="link title" onClick={onOpen} title="Détails">
          {labelOf(attr)}
        </button>
        <span className="sub">{d.name || d.id}</span>
      </div>
      <div className="big">{formatValue(info?.value, info?.decl, attr)}</div>
      {historised && height > 90 && <HistoryChart dev={d.id} attr={attr} unit={info?.decl?.unit} height={Math.max(60, height - 70)} showRanges={false} />}
    </div>
  )
}
