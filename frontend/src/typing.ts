// Effective port types: the "détrompeurs" of the editor.
// The core types some ports "any"; the editor narrows them using the chosen
// device attribute or command argument, so that wrong links are refused early.

import type { Device, NodeType, Port, PortType, TypeDecl } from './api'

export type BlockData = { type: string; params: Record<string, unknown> }

export function declToPort(d?: TypeDecl): PortType {
  switch (d?.type) {
    case 'bool':
      return 'bool'
    case 'int':
    case 'float':
    case 'duration':
    case 'time':
      return 'number'
    case 'enum':
    case 'string':
      return 'string'
    default:
      return 'any'
  }
}

export function splitPath(p: string): [string, string] | null {
  const i = p.lastIndexOf('.')
  if (i <= 0 || i === p.length - 1) return null
  return [p.slice(0, i), p.slice(i + 1)]
}

export function attrDecl(devices: Record<string, Device>, dev: unknown, attr: unknown): TypeDecl | undefined {
  const d = devices[String(dev ?? '')]
  const sp = splitPath(String(attr ?? ''))
  if (!d || !sp) return undefined
  return d.caps[sp[0]]?.attrs?.[sp[1]]
}

export function cmdArgs(devices: Record<string, Device>, dev: unknown, cmd: unknown) {
  const d = devices[String(dev ?? '')]
  const sp = splitPath(String(cmd ?? ''))
  if (!d || !sp) return undefined
  return d.caps[sp[0]]?.cmds?.[sp[1]]
}

export function signalDecl(devices: Record<string, Device>, dev: unknown, sig: unknown) {
  const d = devices[String(dev ?? '')]
  const sp = splitPath(String(sig ?? ''))
  if (!d || !sp) return undefined
  return d.caps[sp[0]]?.signals?.[sp[1]]
}

function inferConst(v: unknown): PortType {
  if (typeof v === 'boolean') return 'bool'
  if (typeof v === 'number') return 'number'
  if (typeof v === 'string') return 'string'
  return 'any'
}

/** Input ports of a block, including dynamic "arg.*" inputs of action.call. */
export function inputPorts(t: NodeType, data: BlockData, devices: Record<string, Device>) {
  const ports = (t.inputs ?? []).map((p) => ({ ...p }))
  if (t.dynamic_inputs === 'arg.') {
    const decl = cmdArgs(devices, data.params.dev, data.params.cmd)
    for (const [name, d] of Object.entries(decl?.args ?? {})) {
      ports.push({ name: `arg.${name}`, type: declToPort(d) })
    }
    // unknown device (connector not started yet): keep the arguments already set
    if (!decl) for (const name of Object.keys((data.params.args ?? {}) as object)) ports.push({ name: `arg.${name}`, type: 'any' as PortType })
  }
  return ports
}

/** Output ports of a block, including one "data.*" output per field of the chosen signal. */
export function outputPorts(t: NodeType, data: BlockData, devices: Record<string, Device>): Port[] {
  const fields = t.dynamic_outputs === 'data.' ? Object.entries(signalDecl(devices, data.params.dev, data.params.sig)?.data ?? {}) : []
  const dynamic = fields.map(([name, d]) => ({ name: `data.${name}`, type: declToPort(d) }))
  return fixedOutputs(t, data, devices).concat(dynamic)
}

/** Type of one port. Dynamic ports of a device that is not there (yet) accept
 * anything, so that the links of a saved automation are kept. */
export function portType(t: NodeType, data: BlockData, devices: Record<string, Device>, port: string, dir: 'in' | 'out'): PortType | undefined {
  const found = (dir === 'out' ? outputPorts : inputPorts)(t, data, devices).find((p) => p.name === port)
  if (found) return found.type
  const prefix = dir === 'out' ? t.dynamic_outputs : t.dynamic_inputs
  const dev = data.params.dev
  return prefix && port.startsWith(prefix) && dev && !devices[String(dev)] ? 'any' : undefined
}

/** Declared type of the value an output carries: an attribute or a signal field. */
export function outputDecl(data: BlockData, port: string, devices: Record<string, Device>): { decl: TypeDecl; path?: string } | undefined {
  if ((data.type === 'trigger.attr' || data.type === 'data.attr') && (port === 'value' || port === 'prev')) {
    const decl = attrDecl(devices, data.params.dev, data.params.attr)
    return decl && { decl, path: String(data.params.attr) }
  }
  if (data.type === 'trigger.signal' && port.startsWith('data.')) {
    const decl = signalDecl(devices, data.params.dev, data.params.sig)?.data?.[port.slice(5)]
    return decl && { decl }
  }
  return undefined
}

function fixedOutputs(t: NodeType, data: BlockData, devices: Record<string, Device>): Port[] {
  return (t.outputs ?? []).map((p) => {
    if (p.type !== 'any') return p
    if ((t.type === 'trigger.attr' || t.type === 'data.attr') && (p.name === 'value' || p.name === 'prev')) {
      return { ...p, type: declToPort(attrDecl(devices, data.params.dev, data.params.attr)) }
    }
    if (t.type === 'data.const') return { ...p, type: inferConst(data.params.value) }
    return p
  })
}

export function compatible(from: PortType, to: PortType) {
  if (from === 'exec' || to === 'exec') return from === to
  return from === to || from === 'any' || to === 'any'
}

export const typeLabel: Record<PortType, string> = {
  exec: 'exécution',
  any: 'valeur',
  bool: 'booléen',
  number: 'nombre',
  string: 'texte',
}

export const categoryLabel: Record<string, string> = {
  trigger: 'Déclencheurs',
  data: 'Données',
  logic: 'Logique',
  math: 'Calcul',
  flow: 'Flux',
  action: 'Actions',
}

export const categoryOrder = ['trigger', 'data', 'logic', 'math', 'flow', 'action']
