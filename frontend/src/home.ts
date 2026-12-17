import { create } from 'zustand'
import { useStore } from './store'
import { api, type Dashboard, type HistoryStatus, type Room, type Widget } from './api'

/** House layout state: rooms, favourites grid, historised attributes. */
type HomeState = {
  rooms: Room[]
  dashboard: Dashboard
  history: Set<string>
  historyStatus: HistoryStatus | null
  error: string | null

  load: () => Promise<void>
  loadRooms: () => Promise<void>
  saveRooms: (rooms: Room[]) => Promise<void>
  setWidgets: (widgets: Widget[]) => void
  saveDashboard: () => Promise<void>
  addFavourite: (dev: string, attr?: string) => Promise<void>
  removeFavourite: (dev: string, attr?: string) => Promise<void>
  toggleHistory: (dev: string, attr: string, on: boolean) => Promise<void>
}

export const histKey = (dev: string, attr: string) => `${dev}\u0000${attr}`

const msg = (e: unknown) => (e instanceof Error ? e.message : String(e))

/** First free spot of a w×h tile, scanning rows top to bottom. */
export function freeSpot(widgets: Widget[], cols: number, w: number, h: number) {
  for (let y = 0; ; y++) {
    for (let x = 0; x + w <= cols; x++) {
      if (!widgets.some((o) => x < o.x + o.w && o.x < x + w && y < o.y + o.h && o.y < y + h)) return { x, y }
    }
  }
}

export const useHome = create<HomeState>((set, get) => ({
  rooms: [],
  dashboard: { cols: 12, widgets: [] },
  history: new Set(),
  historyStatus: null,
  error: null,

  load: async () => {
    try {
      const [rooms, dashboard, hist, historyStatus] = await Promise.all([api.rooms(), api.dashboard(), api.historyConfig(), api.historyStatus()])
      set({ rooms, dashboard, history: new Set(hist.map((p) => histKey(p.dev, p.attr))), historyStatus, error: null })
    } catch (e) {
      set({ error: msg(e) })
    }
  },

  loadRooms: async () => {
    try {
      set({ rooms: await api.rooms() })
    } catch (e) {
      set({ error: msg(e) })
    }
  },

  saveRooms: async (rooms) => {
    try {
      await api.putRooms(rooms)
      await useStore.getState().loadCatalog() // effective rooms of the devices changed
      set({ error: null })
    } catch (e) {
      set({ error: msg(e) })
    }
    await get().loadRooms()
  },

  setWidgets: (widgets) => set((s) => ({ dashboard: { ...s.dashboard, widgets } })),

  saveDashboard: async () => {
    try {
      set({ dashboard: await api.putDashboard(get().dashboard), error: null })
    } catch (e) {
      set({ error: msg(e) })
    }
  },

  addFavourite: async (dev, attr) => {
    const { dashboard } = get()
    const w = attr ? 4 : 3
    const h = 2
    const pos = freeSpot(dashboard.widgets, dashboard.cols, w, h)
    const id = `w${Date.now().toString(36)}`
    set({ dashboard: { ...dashboard, widgets: [...dashboard.widgets, { id, dev, attr: attr || undefined, ...pos, w, h }] } })
    await get().saveDashboard()
  },

  removeFavourite: async (dev, attr) => {
    const { dashboard } = get()
    set({ dashboard: { ...dashboard, widgets: dashboard.widgets.filter((w) => !(w.dev === dev && (w.attr ?? '') === (attr ?? ''))) } })
    await get().saveDashboard()
  },

  toggleHistory: async (dev, attr, on) => {
    try {
      const hist = await api.setHistorised(dev, attr, on)
      set({ history: new Set(hist.map((p) => histKey(p.dev, p.attr))), error: null })
    } catch (e) {
      set({ error: msg(e) })
    }
  },
}))
