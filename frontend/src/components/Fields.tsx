import type { Device, NodeInfo, TypeDecl } from '../api'
import { formatValue, memberLabel, membersOf, type MemberKind } from '../devices'

/** Parses free text as a JSON scalar when it looks like one, otherwise keeps it as text. */
export function parseLoose(s: string): unknown {
  const t = s.trim()
  if (t === '') return undefined
  if (t === 'true') return true
  if (t === 'false') return false
  if (/^-?\d+(\.\d+)?$/.test(t)) return Number(t)
  return s
}

function show(v: unknown) {
  return v === undefined || v === null ? '' : typeof v === 'object' ? JSON.stringify(v) : String(v)
}

type FieldProps<T = unknown> = { value: T; onChange: (v: unknown) => void }

export function TextField({ value, onChange, placeholder }: FieldProps & { placeholder?: string }) {
  return <input className="nodrag field" value={show(value)} placeholder={placeholder} onChange={(e) => onChange(e.target.value || undefined)} />
}

export function LooseField({ value, onChange, placeholder }: FieldProps & { placeholder?: string }) {
  return <input className="nodrag field" defaultValue={show(value)} placeholder={placeholder} onBlur={(e) => onChange(parseLoose(e.target.value))} />
}

export function NumberField({ value, onChange, decl }: FieldProps & { decl?: TypeDecl }) {
  return (
    <span className="num">
      <input
        className="nodrag field"
        type="number"
        value={typeof value === 'number' ? value : ''}
        min={decl?.min}
        max={decl?.max}
        step={decl?.step ?? (decl?.type === 'float' ? 'any' : 1)}
        onChange={(e) => onChange(e.target.value === '' ? undefined : Number(e.target.value))}
      />
      {decl?.unit && <span className="unit">{decl.unit}</span>}
    </span>
  )
}

export function BoolField({ value, onChange }: FieldProps) {
  return <input className="nodrag" type="checkbox" checked={value === true} onChange={(e) => onChange(e.target.checked)} />
}

export function SelectField({ value, onChange, options, empty }: FieldProps & { options: [string, string][]; empty?: string }) {
  const v = show(value)
  const known = options.some(([k]) => k === v)
  return (
    <select className="nodrag field" value={v} onChange={(e) => onChange(e.target.value === '' ? undefined : e.target.value)}>
      {empty !== undefined && <option value="">{empty}</option>}
      {!known && v !== '' && <option value={v}>{v} (inconnu)</option>}
      {options.map(([k, label]) => (
        <option key={k} value={k}>
          {label}
        </option>
      ))}
    </select>
  )
}

/** Editor for a value of a declared protocol type. */
export function TypedField({ decl, value, onChange, empty, path }: FieldProps & { decl?: TypeDecl; empty?: string; path?: string }) {
  switch (decl?.type) {
    case 'bool':
      return (
        <SelectField
          value={value === undefined ? '' : String(value)}
          onChange={(v) => onChange(v === undefined ? undefined : v === 'true')}
          options={[
            ['true', path ? formatValue(true, decl, path) : 'vrai'],
            ['false', path ? formatValue(false, decl, path) : 'faux'],
          ]}
          empty={empty ?? '—'}
        />
      )
    case 'int':
    case 'float':
    case 'duration':
    case 'time':
      return <NumberField value={value} onChange={onChange} decl={decl.type === 'duration' ? { ...decl, unit: 'ms' } : decl} />
    case 'enum':
      return <SelectField value={value} onChange={onChange} options={(decl.values ?? []).map((v) => [v, v])} empty={empty ?? '—'} />
    case 'string':
      return <TextField value={value} onChange={onChange} placeholder={empty} />
    case 'color':
      return <ColourField value={value} onChange={onChange} empty={empty} />
    default:
      return <LooseField value={value} onChange={onChange} placeholder={empty} />
  }
}

/** Attributes, commands or signals of a device, grouped by capability, in plain words. */
export function MemberField({ value, onChange, device, kind }: FieldProps & { device?: Device; kind: MemberKind }) {
  const v = show(value)
  const groups = membersOf(device, kind)
  const known = groups.some((g) => g.items.some((m) => m.path === v))
  const hint = (path: string) => {
    const i = path.lastIndexOf('.')
    const decl = kind === 'attrs' ? device?.caps[path.slice(0, i)]?.attrs?.[path.slice(i + 1)] : undefined
    return decl?.unit ? ` (${decl.unit})` : ''
  }
  return (
    <select className="nodrag field" value={v} title={v || undefined} disabled={!device && !v} onChange={(e) => onChange(e.target.value || undefined)}>
      <option value="">{device ? 'choisir' : 'choisir d’abord l’objet'}</option>
      {!known && v !== '' && <option value={v}>{memberLabel(kind, v)} (inconnu)</option>}
      {groups.map((g) => (
        <optgroup key={g.cap} label={g.label}>
          {g.items.map((m) => (
            <option key={m.path} value={m.path} title={m.path}>
              {m.label}
              {hint(m.path)}
            </option>
          ))}
        </optgroup>
      ))}
    </select>
  )
}

/** Connectors known by the core. */
export function NodeField({ value, onChange, nodes }: FieldProps & { nodes: Record<string, NodeInfo> }) {
  return (
    <SelectField
      value={value}
      onChange={onChange}
      empty="choisir"
      options={Object.values(nodes)
        .sort((a, b) => a.id.localeCompare(b.id))
        .map((n) => [n.id, n.online ? n.id : `${n.id} (hors ligne)`])}
    />
  )
}

type Colour = { h?: number; s?: number; ct?: number }

/** Colour value of the protocol: hue and saturation, or a white temperature. */
export function ColourField({ value, onChange, empty }: FieldProps & { empty?: string }) {
  const c = (value && typeof value === 'object' ? value : undefined) as Colour | undefined
  const mode = !c ? '' : c.ct !== undefined ? 'ct' : 'hs'
  return (
    <span className="colour">
      <select
        className="nodrag field"
        value={mode}
        onChange={(e) => onChange(e.target.value === 'hs' ? { h: 30, s: 100 } : e.target.value === 'ct' ? { ct: 2700 } : undefined)}
      >
        <option value="">{empty ?? '—'}</option>
        <option value="hs">couleur</option>
        <option value="ct">blanc</option>
      </select>
      {mode === 'hs' && (
        <input
          className="nodrag"
          type="color"
          value={hsToHex(c!.h ?? 0, c!.s ?? 100)}
          onChange={(e) => onChange(hexToHs(e.target.value))}
        />
      )}
      {mode === 'ct' && <NumberField value={c!.ct} onChange={(v) => onChange({ ct: typeof v === 'number' ? v : 2700 })} decl={{ type: 'int', unit: 'K', min: 1500, max: 9000, step: 100 }} />}
    </span>
  )
}

function hsToHex(h: number, s: number) {
  const f = (n: number) => {
    const k = (n + h / 60) % 6
    const v = 1 - (s / 100) * Math.max(0, Math.min(k, 4 - k, 1))
    return Math.round(v * 255).toString(16).padStart(2, '0')
  }
  return `#${f(5)}${f(3)}${f(1)}`
}

function hexToHs(hex: string): Colour {
  const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255)
  const max = Math.max(r, g, b)
  const d = max - Math.min(r, g, b)
  if (d === 0) return { h: 0, s: 0 }
  const h = max === r ? ((g - b) / d + 6) % 6 : max === g ? (b - r) / d + 2 : (r - g) / d + 4
  return { h: Math.round(h * 60) % 360, s: Math.round((d / max) * 100) }
}

const DAYS = ['L', 'M', 'M', 'J', 'V', 'S', 'D']

export function DaysField({ value, onChange }: FieldProps) {
  const set = new Set(Array.isArray(value) ? value.map(Number) : [])
  return (
    <span className="days nodrag">
      {DAYS.map((d, i) => (
        <button
          key={i}
          className={set.has(i + 1) ? 'on' : ''}
          title={['lundi', 'mardi', 'mercredi', 'jeudi', 'vendredi', 'samedi', 'dimanche'][i]}
          onClick={() => {
            const s = new Set(set)
            if (s.has(i + 1)) s.delete(i + 1)
            else s.add(i + 1)
            onChange(s.size ? [...s].sort() : undefined)
          }}
        >
          {d}
        </button>
      ))}
    </span>
  )
}
