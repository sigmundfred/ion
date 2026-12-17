import { memo, useEffect, useState } from 'react'
import { Handle, Position, useConnection, useUpdateNodeInternals, type NodeProps } from '@xyflow/react'
import { useStore, portTypeOf, type BlockNode as BlockNodeType } from '../store'
import { attrDecl, cmdArgs, compatible, inputPorts, outputDecl, outputPorts, signalDecl, splitPath, typeLabel } from '../typing'
import { formatValue, type MemberKind } from '../devices'
import { api, type Device, type Param, type Port, type PortType } from '../api'
import { BoolField, DaysField, LooseField, MemberField, NodeField, NumberField, SelectField, TextField, TypedField } from './Fields'
import ObjectPicker from './ObjectPicker'

const portNames: Record<string, string> = {
  out: 'ensuite',
  in: 'exécuter',
  then: 'alors',
  else: 'sinon',
  value: 'valeur',
  prev: 'valeur précédente',
  data: 'données',
  online: 'connecté',
  known: 'connue',
  result: 'résultat',
  hour: 'heure',
  minute: 'minute',
  weekday: 'jour (1 = lundi)',
  err: "message d'erreur",
  error: 'en cas d’échec',
  cond: 'condition',
  a: 'A',
  b: 'B',
  obj: 'objet',
  ms: 'durée (ms)',
}

const paramNames: Record<string, string> = {
  dev: 'objet',
  attr: 'attribut',
  to: 'quand il vaut',
  sig: 'signal',
  node: 'connecteur',
  online: 'état',
  at: 'heure',
  days: 'jours',
  every: 'toutes les (ms)',
  value: 'valeur',
  key: 'clé',
  op: 'opération',
  from: 'de',
  msg: 'message',
  cmd: 'commande',
  ttl: 'délai max (ms)',
}

// protocol argument and signal field names
const fieldNames: Record<string, string> = {
  value: 'valeur',
  transition: 'transition',
  position: 'position',
  target: 'consigne',
  mode: 'mode',
  button: 'bouton',
  kind: 'type d’appui',
  name: 'nom',
  app: 'application',
  key: 'touche',
  repeat: 'répétitions',
  delta: 'variation',
  mac: 'adresse MAC',
  ip: 'adresse IP',
}

function portLabel(p: Port) {
  if (p.name.startsWith('arg.')) return fieldNames[p.name.slice(4)] ?? p.name.slice(4)
  if (p.name.startsWith('data.')) return fieldNames[p.name.slice(5)] ?? p.name.slice(5)
  return portNames[p.name] ?? p.name
}

function paramLabel(type: string, p: Param) {
  if (type === 'logic.time_between' && p.name === 'to') return 'à'
  return paramNames[p.name] ?? p.name
}

const needFor: Record<string, MemberKind> = {
  'trigger.attr': 'attrs',
  'data.attr': 'attrs',
  'action.call': 'cmds',
  'trigger.signal': 'signals',
}

type DragFrom = { nodeId: string; handleId: string; dir: 'in' | 'out' } | null

function Block({ id, data, selected }: NodeProps<BlockNodeType>) {
  const t = useStore((s) => s.types[data.type])
  const devices = useStore((s) => s.devices)
  const setParams = useStore((s) => s.setParams)
  const edges = useStore((s) => s.edges)
  const allNodes = useStore((s) => s.nodes)
  const coreNodes = useStore((s) => s.coreNodes)
  const allWarnings = useStore((s) => s.warnings)
  const hasError = useStore((s) => s.errorNodes.has(id))
  const updateInternals = useUpdateNodeInternals()

  const drag: DragFrom = useConnection((c) =>
    c.inProgress ? { nodeId: c.fromNode.id, handleId: c.fromHandle.id ?? '', dir: c.fromHandle.type === 'source' ? 'out' : 'in' } : null,
  )
  const dragType = useStore((s) => (drag ? portTypeOf(s.nodes, s.types, s.devices, drag.nodeId, drag.handleId, drag.dir) : undefined))

  // Own ports, plus the sockets of links whose device is not there (yet).
  const withLinked = (ports: Port[], linkedPorts: (string | null | undefined)[], prefix?: string) =>
    ports.concat([...new Set(linkedPorts)].filter((h) => !!h && !!prefix && h.startsWith(prefix) && !ports.some((x) => x.name === h)).map((h) => ({ name: h!, type: 'any' })))
  const inputs = t ? withLinked(inputPorts(t, data, devices), edges.filter((e) => e.target === id).map((e) => e.targetHandle), t.dynamic_inputs) : []
  const outputs = t ? withLinked(outputPorts(t, data, devices), edges.filter((e) => e.source === id).map((e) => e.sourceHandle), t.dynamic_outputs) : []
  const handleKey = inputs.map((p) => p.name + p.type).join() + '|' + outputs.map((p) => p.name + p.type).join()
  useEffect(() => updateInternals(id), [id, handleKey, updateInternals])

  if (!t) return <div className="block err">Type inconnu : {data.type}</div>

  const linked = new Set(edges.filter((e) => e.target === id).map((e) => e.targetHandle))
  const p = data.params
  const set = (patch: Record<string, unknown>) => setParams(id, patch)
  const inputNames = new Set(inputs.map((i) => i.name))

  // During a drag, mark every socket as accepting or refusing the link (the "détrompeur").
  const compat = (dir: 'in' | 'out', type: PortType) => {
    if (!drag || !dragType) return ''
    if (drag.nodeId === id || drag.dir === dir) return 'incompat'
    const ok = dir === 'in' ? compatible(dragType, type) : compatible(type, dragType)
    return ok ? 'compat' : 'incompat'
  }

  const clearDependent = (keys: string[]) => Object.fromEntries(keys.filter((k) => t.params?.some((x) => x.name === k)).map((k) => [k, undefined]))

  // Another device: keep the attribute, command or signal if it has the same one.
  const pickDevice = (dev: string | undefined) => {
    const nd = dev ? devices[dev] : undefined
    const has = (kind: MemberKind, path: unknown) => {
      const sp = splitPath(String(path ?? ''))
      return !!nd && !!sp && !!nd.caps[sp[0]]?.[kind]?.[sp[1]]
    }
    set({
      dev,
      ...(has('attrs', p.attr) ? {} : clearDependent(['attr', 'to'])),
      ...(has('cmds', p.cmd) ? {} : clearDependent(['cmd', 'args'])),
      ...(has('signals', p.sig) ? {} : clearDependent(['sig', 'match'])),
    })
  }
  const device = devices[String(p.dev ?? '')]

  /** Declared type of the value compared with input `port`, to offer its real values. */
  const comparedWith = (port: string) => {
    if (t.type !== 'logic.compare') return undefined
    const e = edges.find((x) => x.target === id && x.targetHandle === (port === 'a' ? 'b' : 'a'))
    const src = e && allNodes.find((n) => n.id === e.source)
    return src ? outputDecl(src.data, e.sourceHandle ?? '', devices) : undefined
  }

  const paramEditor = (param: Param) => {
    const v = p[param.name]
    switch (param.type) {
      case 'device':
        return <ObjectPicker value={v} need={needFor[t.type]} onChange={pickDevice} />
      case 'attr':
        return <MemberField kind="attrs" device={device} value={v} onChange={(nv) => set({ attr: nv, ...clearDependent(['to']) })} />
      case 'cmd':
        return <MemberField kind="cmds" device={device} value={v} onChange={(nv) => set({ cmd: nv, args: undefined })} />
      case 'signal':
        return <MemberField kind="signals" device={device} value={v} onChange={(nv) => set({ sig: nv, match: undefined })} />
      case 'days':
        return <DaysField value={v} onChange={(nv) => set({ days: nv })} />
      case 'time':
        return <input className="nodrag field" type="time" value={typeof v === 'string' ? v : ''} onChange={(e) => set({ [param.name]: e.target.value || undefined })} />
      case 'number':
        return <NumberField value={v} onChange={(nv) => set({ [param.name]: nv })} />
      case 'bool':
        return (
          <SelectField
            value={v === undefined ? '' : String(v)}
            onChange={(nv) => set({ [param.name]: nv === undefined ? undefined : nv === 'true' })}
            options={[
              ['true', 'connecté'],
              ['false', 'déconnecté'],
            ]}
            empty="les deux"
          />
        )
      case 'string':
        if (t.type === 'trigger.node') return <NodeField value={v} nodes={coreNodes} onChange={(nv) => set({ node: nv })} />
        return param.options ? (
          <SelectField value={v} onChange={(nv) => set({ [param.name]: nv })} options={param.options.map((o) => [o, o])} />
        ) : (
          <TextField value={v} onChange={(nv) => set({ [param.name]: nv })} />
        )
      default:
        if (t.type === 'trigger.attr' && param.name === 'to') {
          return <TypedField decl={attrDecl(devices, p.dev, p.attr)} path={String(p.attr ?? '')} value={v} onChange={(nv) => set({ to: nv })} empty="toute valeur" />
        }
        return <LooseField value={v} onChange={(nv) => set({ [param.name]: nv })} />
    }
  }

  const matchRows = () => {
    const decl = signalDecl(devices, p.dev, p.sig)
    const match = (p.match ?? {}) as Record<string, unknown>
    return Object.entries(decl?.data ?? {}).map(([k, d]) => (
      <div className="row param" key={`m-${k}`}>
        <label>si {fieldNames[k] ?? k}</label>
        <TypedField
          decl={d}
          value={match[k]}
          empty="tous"
          onChange={(nv) => {
            const m = { ...match, [k]: nv }
            if (nv === undefined) delete m[k]
            set({ match: Object.keys(m).length ? m : undefined })
          }}
        />
      </div>
    ))
  }

  const inlineInput = (port: Port) => {
    if (port.type === 'exec' || linked.has(port.name)) return null
    if (port.name.startsWith('arg.')) {
      const name = port.name.slice(4)
      const decl = cmdArgs(devices, p.dev, p.cmd)?.args?.[name]
      const args = (p.args ?? {}) as Record<string, unknown>
      const setArg = (nv: unknown) => {
        const a = { ...args, [name]: nv }
        if (nv === undefined) delete a[name]
        set({ args: Object.keys(a).length ? a : undefined })
      }
      // the only argument naming another device
      if (p.cmd === 'x-sonos.group.join' && name === 'target') {
        return <ObjectPicker value={args[name]} filter={(d) => !!d.caps['x-sonos.group'] && d.id !== p.dev} onChange={setArg} />
      }
      return <TypedField decl={decl} value={args[name]} onChange={setArg} />
    }
    const v = p[port.name]
    const other = comparedWith(port.name)
    if (other) return <TypedField decl={other.decl} path={other.path} value={v} onChange={(nv) => set({ [port.name]: nv })} />
    switch (port.type) {
      case 'bool':
        return <BoolField value={v} onChange={(nv) => set({ [port.name]: nv })} />
      case 'number':
        return <NumberField value={v} onChange={(nv) => set({ [port.name]: nv })} />
      case 'string':
        return <TextField value={v} onChange={(nv) => set({ [port.name]: nv })} />
      default:
        return <LooseField value={v} onChange={(nv) => set({ [port.name]: nv })} placeholder="valeur" />
    }
  }

  const warnings = allWarnings.filter((w) => w.node === id)
  const live = (t.type === 'trigger.attr' || t.type === 'data.attr') && p.dev && p.attr ? devices[String(p.dev)]?.state[String(p.attr)] : undefined
  const requiredArgs = cmdArgs(devices, p.dev, p.cmd)?.required ?? []
  const params = (t.params ?? []).filter((x) => !inputNames.has(x.name) && x.type !== 'args' && x.type !== 'match')

  return (
    <div className={`block cat-${t.category}${selected ? ' selected' : ''}${hasError ? ' has-error' : warnings.length ? ' has-warning' : ''}`}>
      <div className="head">
        <span className="label">{t.label}</span>
        <span className="bid">{id}</span>
      </div>
      {outputs.map((o) => (
        <div className="row out" key={`o-${o.name}`}>
          <span className="plabel" title={typeLabel[o.type]}>
            {portLabel(o)}
            {o.name === 'value' && live !== undefined && <span className="live">{formatValue(live, attrDecl(devices, p.dev, p.attr), String(p.attr))}</span>}
          </span>
          <Handle type="source" position={Position.Right} id={o.name} className={`sock t-${o.type} ${compat('out', o.type)}`} />
        </div>
      ))}
      {params.map((param) => (
        <div className="row param" key={`p-${param.name}`}>
          <label>
            {paramLabel(t.type, param)}
            {param.required && p[param.name] === undefined && <span className="req"> *</span>}
          </label>
          {paramEditor(param)}
        </div>
      ))}
      {t.type === 'trigger.signal' && matchRows()}
      {inputs.map((i) => (
        <div className="row in" key={`i-${i.name}`}>
          <Handle type="target" position={Position.Left} id={i.name} className={`sock t-${i.type} ${compat('in', i.type)}`} />
          <span className="plabel" title={typeLabel[i.type]}>
            {portLabel(i)}
            {i.name.startsWith('arg.') &&
              requiredArgs.includes(i.name.slice(4)) &&
              !linked.has(i.name) &&
              ((p.args ?? {}) as Record<string, unknown>)[i.name.slice(4)] === undefined && <span className="req"> *</span>}
          </span>
          {inlineInput(i)}
        </div>
      ))}
      {t.type === 'action.call' && device && p.cmd !== undefined && (
        <TryButton
          key={`${device.id} ${p.cmd} ${JSON.stringify(p.args)}`}
          device={device}
          cmd={String(p.cmd)}
          args={(p.args ?? {}) as Record<string, unknown>}
          blocked={
            [...linked].some((h) => h?.startsWith('arg.'))
              ? 'Un argument vient d’un autre bloc : il n’est connu qu’à l’exécution.'
              : warnings.length
                ? warnings.map((w) => w.msg).join('\n')
                : undefined
          }
        />
      )}
      {warnings.map((w, i) => (
        <div className="warn" key={`w-${i}`}>
          ⚠ {w.msg}
        </div>
      ))}
    </div>
  )
}

/** Sends the command right away, to check on the real device what the block will do. */
function TryButton({ device, cmd, args, blocked }: { device: Device; cmd: string; args: Record<string, unknown>; blocked?: string }) {
  const [result, setResult] = useState<{ ok: boolean; msg: string } | null>(null)
  const [busy, setBusy] = useState(false)
  const run = async () => {
    setBusy(true)
    setResult(null)
    try {
      await api.action(device.id, cmd, args)
      setResult({ ok: true, msg: 'fait' })
    } catch (e) {
      setResult({ ok: false, msg: e instanceof Error ? e.message : String(e) })
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="row try">
      <button className="nodrag small" disabled={busy || !!blocked} title={blocked ?? 'Envoie la commande maintenant'} onClick={run}>
        {busy ? 'Envoi…' : 'Essayer'}
      </button>
      {result && <span className={result.ok ? 'ok' : 'ko'}>{result.msg}</span>}
    </div>
  )
}

export default memo(Block)
