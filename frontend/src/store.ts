import { create } from 'zustand'
import type { Connection, Edge, EdgeChangeset, Node, NodeChangeset } from '@xyflow/react'
import { api, ApiError, type CoreEvent, type Device, type Graph, type NodeInfo, type NodeType, type Warning } from './api'
import { compatible, portType, type BlockData } from './typing'

export type BlockNode = Node<BlockData, 'block'>
export type LinkEdge = Edge<{ portType?: string }>

type Meta = { id: string; name: string; enabled: boolean; mode: 'single' | 'restart' | 'parallel' }

type State = {
  types: Record<string, NodeType>
  devices: Record<string, Device>
  coreNodes: Record<string, NodeInfo>
  automations: Graph[]
  loadError: string | null
  connected: boolean
  events: CoreEvent[]

  meta: Meta | null
  isNew: boolean
  nodes: BlockNode[]
  edges: LinkEdge[]
  dirty: boolean
  errors: string[]
  errorNodes: Set<string>
  /** References of the open automation that do not match the real devices. */
  warnings: Warning[]
  status: string

  loadCatalog: () => Promise<void>
  refreshAutomations: () => Promise<void>
  onEvent: (e: CoreEvent) => void
  setConnected: (c: boolean) => void

  open: (g: Graph) => void
  newAutomation: (id: string, name: string) => void
  setMeta: (m: Partial<Meta>) => void
  onNodesChange: (c: NodeChangeset<BlockNode>) => void
  onEdgesChange: (c: EdgeChangeset<LinkEdge>) => void
  isValidConnection: (c: Connection | Edge) => boolean
  connect: (c: Connection) => void
  addBlock: (type: string, x: number, y: number, params?: Record<string, unknown>) => void
  check: () => Promise<void>
  setParams: (id: string, patch: Record<string, unknown>) => void
  save: () => Promise<void>
  remove: () => Promise<void>
}

let seq = 0
function newId(type: string, taken: Set<string>) {
  const base = type.split('.').pop()!.replace(/[^a-z0-9_]/gi, '')
  let id = base
  while (taken.has(id)) id = `${base}${++seq}`
  return id
}

/** Places blocks without a saved position: one column per link depth, left to right. */
function autoLayout(g: Graph) {
  const depth: Record<string, number> = {}
  for (const n of g.nodes) depth[n.id] = 0
  const links = g.links.map((l) => [l.from.split('.')[0], l.to.split('.')[0]])
  for (let i = 0; i < g.nodes.length; i++) {
    for (const [a, b] of links) if (depth[b] !== undefined && depth[a] !== undefined && depth[b] < depth[a] + 1) depth[b] = depth[a] + 1
  }
  const rows: Record<number, number> = {}
  const out: Record<string, { x: number; y: number }> = {}
  for (const n of g.nodes) {
    const d = depth[n.id]
    const y = rows[d] ?? 0
    out[n.id] = { x: d * 320, y }
    rows[d] = y + 80 + 34 * (Object.keys(n.params ?? {}).length + 3)
  }
  return out
}

export function toFlow(g: Graph, types: Record<string, NodeType>, devices: Record<string, Device>) {
  const auto = autoLayout(g)
  const nodes: BlockNode[] = g.nodes.map((n) => ({
    id: n.id,
    type: 'block',
    position: n.ui ? { x: n.ui.x, y: n.ui.y } : auto[n.id],
    data: { type: n.type, params: { ...(n.params ?? {}) } },
  }))
  const edges: LinkEdge[] = g.links.map((l) => {
    const [s, ...sp] = l.from.split('.')
    const [t, ...tp] = l.to.split('.')
    return edgeFor({ source: s, sourceHandle: sp.join('.'), target: t, targetHandle: tp.join('.') }, nodes, types, devices)
  })
  return { nodes, edges }
}

export function portTypeOf(nodes: BlockNode[], types: Record<string, NodeType>, devices: Record<string, Device>, id: string, port: string, dir: 'in' | 'out') {
  const n = nodes.find((x) => x.id === id)
  const t = n && types[n.data.type]
  if (!n || !t) return undefined
  return portType(t, n.data, devices, port, dir)
}

function edgeFor(c: { source: string; sourceHandle?: string | null; target: string; targetHandle?: string | null }, nodes: BlockNode[], types: Record<string, NodeType>, devices: Record<string, Device>): LinkEdge {
  const type = portTypeOf(nodes, types, devices, c.source, c.sourceHandle ?? '', 'out') ?? 'any'
  return {
    id: `${c.source}.${c.sourceHandle}->${c.target}.${c.targetHandle}`,
    source: c.source,
    sourceHandle: c.sourceHandle,
    target: c.target,
    targetHandle: c.targetHandle,
    type: 'typed',
    data: { portType: type },
  }
}

function reaches(edges: LinkEdge[], from: string, to: string) {
  const seen = new Set<string>()
  const stack = [from]
  while (stack.length) {
    const n = stack.pop()!
    if (n === to) return true
    if (seen.has(n)) continue
    seen.add(n)
    for (const e of edges) if (e.source === n) stack.push(e.target)
  }
  return false
}

export function toGraph(meta: Meta, nodes: BlockNode[], edges: LinkEdge[]): Graph {
  return {
    id: meta.id,
    name: meta.name || undefined,
    enabled: meta.enabled ? undefined : false,
    mode: meta.mode === 'single' ? undefined : meta.mode,
    nodes: nodes.map((n) => {
      const params = Object.fromEntries(Object.entries(n.data.params).filter(([, v]) => v !== undefined && v !== ''))
      return {
        id: n.id,
        type: n.data.type,
        params: Object.keys(params).length ? params : undefined,
        ui: { x: Math.round(n.position.x), y: Math.round(n.position.y) },
      }
    }),
    links: edges.map((e) => ({ from: `${e.source}.${e.sourceHandle}`, to: `${e.target}.${e.targetHandle}` })),
  }
}

/** Node ids mentioned in the core's validation errors. */
function nodesInErrors(errors: string[]) {
  const ids = new Set<string>()
  for (const e of errors) {
    for (const m of e.matchAll(/node ([A-Za-z0-9_-]+)/g)) ids.add(m[1])
    for (const m of e.matchAll(/(?:^|\s)([A-Za-z0-9_-]+)\.[A-Za-z0-9_.]+/g)) ids.add(m[1])
  }
  return ids
}

export const useStore = create<State>((set, get) => ({
  types: {},
  devices: {},
  coreNodes: {},
  automations: [],
  loadError: null,
  connected: false,
  events: [],

  meta: null,
  isNew: false,
  nodes: [],
  edges: [],
  dirty: false,
  errors: [],
  errorNodes: new Set(),
  warnings: [],
  status: '',

  loadCatalog: async () => {
    try {
      const [types, devices, nodes, automations] = await Promise.all([api.nodeTypes(), api.devices(), api.nodes(), api.automations()])
      set({
        types: Object.fromEntries(types.map((t) => [t.type, t])),
        devices: Object.fromEntries(devices.map((d) => [d.id, d])),
        coreNodes: Object.fromEntries(nodes.map((n) => [n.id, n])),
        automations,
        loadError: null,
      })
    } catch (e) {
      set({ loadError: e instanceof Error ? e.message : String(e) })
    }
  },

  refreshAutomations: async () => set({ automations: await api.automations() }),

  onEvent: (e) => {
    if (e.type === 'device.seen') {
      // Frequent and without content: dates the object, not kept in the event list.
      set((s) => {
        const d = e.dev ? s.devices[e.dev] : undefined
        if (!d) return {}
        const from = e.from ?? d.id
        const members = d.members?.map((m) => (m.id === from ? { ...m, seen: Math.max(m.seen ?? 0, e.ts) } : m))
        return { devices: { ...s.devices, [d.id]: { ...d, seen: Math.max(d.seen ?? 0, e.ts), members } } }
      })
      return
    }
    set((s) => ({ events: [e, ...s.events].slice(0, 100) }))
    if (e.type === 'attr.changed' && e.dev && e.attr) {
      set((s) => {
        const d = s.devices[e.dev!]
        if (!d) return {}
        return { devices: { ...s.devices, [d.id]: { ...d, state: { ...d.state, [e.attr!]: e.value } } } }
      })
    } else if (e.type.startsWith('device.') || e.type.startsWith('node.')) {
      Promise.all([api.devices(), api.nodes()])
        .then(([devices, nodes]) =>
          set({
            devices: Object.fromEntries(devices.map((d) => [d.id, d])),
            coreNodes: Object.fromEntries(nodes.map((n) => [n.id, n])),
          }),
        )
        .catch(() => {})
    }
  },

  setConnected: (connected) => set({ connected }),

  open: (g) => {
    const { types, devices } = get()
    const { nodes, edges } = toFlow(g, types, devices)
    set({
      meta: { id: g.id, name: g.name ?? '', enabled: g.enabled !== false, mode: g.mode ?? 'single' },
      isNew: false,
      nodes,
      edges,
      dirty: false,
      errors: [],
      errorNodes: new Set(),
      status: '',
    })
  },

  newAutomation: (id, name) =>
    set({
      meta: { id, name, enabled: true, mode: 'single' },
      isNew: true,
      nodes: [],
      edges: [],
      dirty: true,
      errors: [],
      errorNodes: new Set(),
      status: 'Nouvelle automatisation : ajoutez un déclencheur (Maj+A ou palette).',
    }),

  setMeta: (m) => set((s) => (s.meta ? { meta: { ...s.meta, ...m }, dirty: true } : {})),

  onNodesChange: (changes) =>
    set((s) => {
      const nodes = changes.applyTo(s.nodes)
      const ids = new Set(nodes.map((n) => n.id))
      const edges = s.edges.filter((e) => ids.has(e.source) && ids.has(e.target))
      const structural = nodes.length !== s.nodes.length || nodes.some((n, i) => n.position !== s.nodes[i]?.position)
      return { nodes, edges, dirty: s.dirty || structural }
    }),

  onEdgesChange: (changes) =>
    set((s) => {
      const edges = changes.applyTo(s.edges)
      return { edges, dirty: s.dirty || edges.length !== s.edges.length }
    }),

  isValidConnection: (c) => {
    const { nodes, edges, types, devices } = get()
    if (c.source === c.target) return false
    const from = portTypeOf(nodes, types, devices, c.source, c.sourceHandle ?? '', 'out')
    const to = portTypeOf(nodes, types, devices, c.target, c.targetHandle ?? '', 'in')
    if (!from || !to || !compatible(from, to)) return false
    // no cycles (ignore the link this one would replace)
    const others = to === 'exec' ? edges : edges.filter((e) => !(e.target === c.target && e.targetHandle === c.targetHandle))
    return !reaches(others, c.target, c.source)
  },

  connect: (c) =>
    set((s) => {
      const to = portTypeOf(s.nodes, s.types, s.devices, c.target, c.targetHandle ?? '', 'in')
      // a data input takes one link: the new one replaces the old one
      let edges = to === 'exec' ? s.edges : s.edges.filter((e) => !(e.target === c.target && e.targetHandle === c.targetHandle))
      const e = edgeFor(c, s.nodes, s.types, s.devices)
      edges = edges.filter((x) => x.id !== e.id).concat(e)
      return { edges, dirty: true }
    }),

  addBlock: (type, x, y, preset) =>
    set((s) => {
      const id = newId(type, new Set(s.nodes.map((n) => n.id)))
      const t = s.types[type]
      const params: Record<string, unknown> = {}
      for (const p of t?.params ?? []) if (p.options?.length) params[p.name] = p.options[0]
      Object.assign(params, preset)
      const node: BlockNode = { id, type: 'block', position: { x, y }, data: { type, params }, selected: true }
      return { nodes: [...s.nodes.map((n) => ({ ...n, selected: false })), node], dirty: true }
    }),

  setParams: (id, patch) =>
    set((s) => {
      const nodes = s.nodes.map((n) => (n.id === id ? { ...n, data: { ...n.data, params: { ...n.data.params, ...patch } } } : n))
      // drop links whose ports disappeared or no longer match (e.g. another device chosen)
      const edges = s.edges
        .filter((e) => {
          const from = portTypeOf(nodes, s.types, s.devices, e.source, e.sourceHandle ?? '', 'out')
          const to = portTypeOf(nodes, s.types, s.devices, e.target, e.targetHandle ?? '', 'in')
          return from && to && compatible(from, to)
        })
        .map((e) => edgeFor(e, nodes, s.types, s.devices))
      return { nodes, edges, dirty: true }
    }),

  check: async () => {
    const { meta, nodes, edges } = get()
    if (!meta || nodes.length === 0) return set({ warnings: [] })
    try {
      const warnings = await api.checkAutomation(toGraph(meta, nodes, edges))
      if (get().meta?.id === meta.id) set({ warnings })
    } catch {
      set({ warnings: [] }) // core unreachable, or older than this editor
    }
  },

  save: async () => {
    const { meta, nodes, edges } = get()
    if (!meta) return
    set({ status: 'Enregistrement…' })
    try {
      await api.putAutomation(toGraph(meta, nodes, edges))
      set({ dirty: false, isNew: false, errors: [], errorNodes: new Set(), status: 'Enregistré et actif dans le core.' })
      await get().refreshAutomations()
    } catch (e) {
      const errors = e instanceof ApiError ? e.errors : [String(e)]
      set({ errors, errorNodes: nodesInErrors(errors), status: 'Le core a refusé cette automatisation.' })
    }
  },

  remove: async () => {
    const { meta, isNew } = get()
    if (!meta) return
    if (!isNew) await api.deleteAutomation(meta.id)
    set({ meta: null, nodes: [], edges: [], dirty: false, errors: [], status: `« ${meta.name || meta.id} » supprimée.` })
    await get().refreshAutomations()
  },
}))
