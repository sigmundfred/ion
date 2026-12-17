// Client for the Ion core HTTP API.

export type TypeDecl = {
  type: 'bool' | 'int' | 'float' | 'enum' | 'string' | 'color' | 'duration' | 'time'
  unit?: string
  min?: number
  max?: number
  step?: number
  values?: string[]
}

export type CapDecl = {
  attrs?: Record<string, TypeDecl>
  cmds?: Record<string, { args?: Record<string, TypeDecl>; required?: string[] }>
  signals?: Record<string, { data?: Record<string, TypeDecl> }>
}

export type Device = {
  id: string
  node: string
  name?: string
  room?: string
  vendor?: string
  model?: string
  /** Network address (aa:bb:cc:dd:ee:ff) if a connector knows it. */
  mac?: string
  caps: Record<string, CapDecl>
  state: Record<string, unknown>
  /** When its connector last received a message from it (Unix ms), even one that changed nothing; for a merged object, the latest of its members. */
  seen?: number
  /** Technical devices merged into this object (the object itself first); absent for a device seen by one connector. */
  members?: DeviceMember[]
}

export type DeviceMember = {
  id: string
  node: string
  name?: string
  vendor?: string
  model?: string
  mac?: string
  /** Its connector declares it right now. */
  present: boolean
  /** Last message received from this technical device (Unix ms). */
  seen?: number
  /** Capabilities this member brings to the object. */
  caps: string[]
}

/** Two objects that share a MAC address: probably one device seen by two connectors. */
export type LinkSuggestion = { obj: string; obj_name: string; dev: string; dev_name: string; mac: string }

export type NodeInfo = {
  id: string
  online: boolean
  kind?: string
  version?: string
  proto?: number[]
  host?: { os?: string; arch?: string }
  features?: string[]
  last_seen?: string
  /** Pairing window opened by the core (absent when closed). */
  pairing_since?: string
  pairing_until?: string
}

/** A connector the core can run on its own machine (child process of the core). */
export type ServiceInfo = {
  name: string
  /** Node id the connector announces. */
  node: string
  bin: string
  args?: string[]
  autostart?: boolean
  state: 'stopped' | 'running' | 'stopping' | 'restarting' | 'failed'
  pid?: number
  since?: string
  restarts: number
  last_exit?: string
}

export type Port = { name: string; type: PortType }
export type PortType = 'exec' | 'any' | 'bool' | 'number' | 'string'
export type Param = { name: string; type: string; required?: boolean; options?: string[] }

export type NodeType = {
  type: string
  category: Category
  label: string
  params?: Param[]
  inputs?: Port[]
  outputs?: Port[]
  dynamic_inputs?: string
  dynamic_outputs?: string
}

export type Category = 'trigger' | 'data' | 'logic' | 'math' | 'flow' | 'action'

export type GraphNode = {
  id: string
  type: string
  params?: Record<string, unknown>
  ui?: { x: number; y: number }
}

export type Graph = {
  id: string
  name?: string
  enabled?: boolean
  mode?: 'single' | 'restart' | 'parallel'
  nodes: GraphNode[]
  links: { from: string; to: string }[]
}

/** A block reference that does not match the real devices (saving stays possible). */
export type Warning = { node: string; param?: string; code: string; msg: string }

export type CoreEvent = {
  type: string
  ts: number
  node?: string
  dev?: string
  attr?: string
  value?: unknown
  prev?: unknown
  sig?: string
  data?: Record<string, unknown>
  /** Technical device that produced the event, when `dev` is the object it is merged into. */
  from?: string
}

export class ApiError extends Error {
  status: number
  code: string
  errors: string[]
  constructor(status: number, body: { code?: string; msg?: string; errors?: string[] }) {
    super(body.msg || body.errors?.join('\n') || body.code || `HTTP ${status}`)
    this.status = status
    this.code = body.code ?? 'http_error'
    this.errors = body.errors ?? (body.msg ? [body.msg] : [])
  }
}

const KEY = 'ion.settings'
const OLD_KEY = 'cocoon.settings' // name of the project before Ion

export type Settings = { baseUrl: string; token: string }

export function loadSettings(): Settings {
  try {
    return { baseUrl: '', token: '', ...JSON.parse(localStorage.getItem(KEY) ?? localStorage.getItem(OLD_KEY) ?? '{}') }
  } catch {
    return { baseUrl: '', token: '' }
  }
}

export function saveSettings(s: Settings) {
  localStorage.setItem(KEY, JSON.stringify(s))
}

function url(path: string) {
  const { baseUrl } = loadSettings()
  return baseUrl.replace(/\/$/, '') + path
}

/** URL of a camera's live stream (fragmented MP4) or still image, relayed by the core.
 * The token goes in the query: an <img> or a streamed fetch may not carry headers everywhere. */
export function cameraUrl(dev: string, file: 'live.mp4' | 'snapshot.jpg') {
  const { token } = loadSettings()
  return url(`/api/devices/${encodeURIComponent(dev)}/camera/${file}`) + (token ? `?access_token=${encodeURIComponent(token)}` : '')
}

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const { token } = loadSettings()
  const headers: Record<string, string> = {}
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  if (token) headers.Authorization = `Bearer ${token}`
  const res = await fetch(url(path), { method, headers, body: body === undefined ? undefined : JSON.stringify(body) })
  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new ApiError(res.status, data)
  return data as T
}

export type Room = { id: string; name: string; icon?: string; devices?: number; discovered?: boolean }

export type Widget = { id: string; dev: string; attr?: string; x: number; y: number; w: number; h: number }
export type Dashboard = { cols: number; widgets: Widget[] }

export type HistPoint = { dev: string; attr: string }
export type Sample = { t: number; v: unknown }
export type HistoryResult = { dev: string; attr: string; from: number; to: number; numeric: boolean; points: Sample[] }
export type HistoryStatus = {
  enabled: boolean
  url?: string
  bucket?: string
  version?: number
  buffered: number
  written: number
  dropped: number
  last_error?: string
  last_write?: string
}

export const api = {
  nodeTypes: () => call<NodeType[]>('GET', '/api/node-types'),
  devices: () => call<Device[]>('GET', '/api/devices'),
  nodes: () => call<NodeInfo[]>('GET', '/api/nodes'),
  /** Opens pairing for `ms` milliseconds; 0 closes it. */
  pair: (node: string, ms: number) => call<NodeInfo>('POST', `/api/nodes/${encodeURIComponent(node)}/pair`, { duration: ms }),
  sync: (node: string) => call<{ status: string }>('POST', `/api/nodes/${encodeURIComponent(node)}/sync`),
  /** Connectors the core can start; [] for a core without supervisor. */
  services: () => call<ServiceInfo[]>('GET', '/api/services').catch((e) => (e instanceof ApiError && e.status === 404 ? [] : Promise.reject(e))),
  serviceLogs: (name: string) => call<string[]>('GET', `/api/services/${encodeURIComponent(name)}/logs`),
  /** Starts a local connector (run by the core). */
  startNode: (node: string) => call<unknown>('POST', `/api/nodes/${encodeURIComponent(node)}/start`),
  /** Stops a connector: the core's child process, or any connector through the protocol. */
  stopNode: (node: string) => call<unknown>('POST', `/api/nodes/${encodeURIComponent(node)}/stop`),
  /** Restarts a local connector; one launched outside the core (dev.sh) is taken over by the core. */
  restartNode: (node: string) => call<unknown>('POST', `/api/nodes/${encodeURIComponent(node)}/restart`),
  automations: () => call<Graph[]>('GET', '/api/automations'),
  putAutomation: (g: Graph) => call<Graph>('PUT', `/api/automations/${encodeURIComponent(g.id)}`, g),
  checkAutomation: (g: Graph) => call<Warning[]>('POST', '/api/automations/check', g),
  deleteAutomation: (id: string) => call<void>('DELETE', `/api/automations/${encodeURIComponent(id)}`),
  rooms: () => call<Room[]>('GET', '/api/rooms'),
  putRooms: (rooms: Room[]) => call<Room[]>('PUT', '/api/rooms', rooms.map(({ id, name, icon }) => ({ id, name, icon }))),
  dashboard: () => call<Dashboard>('GET', '/api/dashboard'),
  putDashboard: (d: Dashboard) => call<Dashboard>('PUT', '/api/dashboard', d),
  historyConfig: () => call<HistPoint[]>('GET', '/api/history/config'),
  setHistorised: (dev: string, attr: string, enabled: boolean) => call<HistPoint[]>('POST', '/api/history/config', { dev, attr, enabled }),
  historyStatus: () => call<HistoryStatus>('GET', '/api/history/status'),
  history: (dev: string, attr: string, range: string) =>
    call<HistoryResult>('GET', `/api/history/${encodeURIComponent(dev)}?attr=${encodeURIComponent(attr)}&range=${encodeURIComponent(range)}`),
  setRoom: (dev: string, room: string) => call<Device>('POST', `/api/devices/${encodeURIComponent(dev)}/room`, { room }),
  rename: (dev: string, name: string) => call<Device>('POST', `/api/devices/${encodeURIComponent(dev)}/rename`, { name }),
  linkSuggestions: () => call<LinkSuggestion[]>('GET', '/api/links/suggestions'),
  /** Merges `dev` into the object `obj`: one object for both from now on. */
  link: (obj: string, dev: string) => call<Device>('POST', `/api/devices/${encodeURIComponent(obj)}/links`, { dev }),
  /** Takes a technical device out of its object; on the object itself, separates every device. */
  unlink: (dev: string) => call<Device | { status: string }>('POST', `/api/devices/${encodeURIComponent(dev)}/unlink`),
  /** The two devices are different: stop proposing to merge them. */
  dismissLink: (a: string, b: string) => call<LinkSuggestion[]>('POST', '/api/links/dismiss', { a, b }),
  action: (dev: string, cmd: string, args: Record<string, unknown> = {}) =>
    call<{ status: string; result?: Record<string, unknown> }>('POST', `/api/devices/${encodeURIComponent(dev)}/actions`, { cmd, args }),
}

/** Subscribes to the core event stream. Returns a function that closes it. */
export function subscribeEvents(onEvent: (e: CoreEvent) => void, onState: (connected: boolean) => void) {
  const { token } = loadSettings()
  const es = new EventSource(url('/api/events') + (token ? `?access_token=${encodeURIComponent(token)}` : ''))
  const types = ['attr.changed', 'signal', 'device.added', 'device.updated', 'device.removed', 'device.seen', 'node.online', 'node.offline', 'node.updated']
  for (const t of types) es.addEventListener(t, (m) => onEvent(JSON.parse((m as MessageEvent).data)))
  es.onopen = () => onState(true)
  es.onerror = () => onState(false)
  return () => es.close()
}
