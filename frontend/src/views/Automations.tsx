import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Background, BackgroundVariant, Controls, MiniMap, ReactFlow, ReactFlowProvider, useNodesInitialized, useReactFlow } from '@xyflow/react'
import '@xyflow/react/dist/style.css'
import { useStore } from '../store'
import { themeVar, useTheme } from '../theme'
import BlockNode from '../components/BlockNode'
import TypedEdge from '../components/TypedEdge'
import AddMenu, { type Pick } from '../components/AddMenu'
import Sidebar from '../components/Sidebar'
import TopBar from '../components/TopBar'
import BottomPanel from '../components/BottomPanel'

const nodeTypes = { block: BlockNode }
const edgeTypes = { typed: TypedEdge }

/** Minimap colour of a block category, from the active theme. */
const categoryColor = (cat?: string) => (cat && themeVar(`cat-${cat}`)) || themeVar('cat-flow')

/** Keeps the block menu inside the canvas. */
const fit = (at: number, size: number, menu: number) => Math.max(0, Math.min(at, size - menu - 8))

function Canvas() {
  const nodes = useStore((s) => s.nodes)
  const edges = useStore((s) => s.edges)
  const meta = useStore((s) => s.meta)
  const types = useStore((s) => s.types)
  // Re-render the minimap colours when the theme changes.
  useTheme((s) => s.active)
  useTheme((s) => s.custom)
  const onNodesChange = useStore((s) => s.onNodesChange)
  const onEdgesChange = useStore((s) => s.onEdgesChange)
  const isValidConnection = useStore((s) => s.isValidConnection)
  const connect = useStore((s) => s.connect)
  const addBlock = useStore((s) => s.addBlock)
  const { screenToFlowPosition, fitView } = useReactFlow()
  const initialized = useNodesInitialized()
  const fitted = useRef<string | null>(null)
  const [menu, setMenu] = useState<{ x: number; y: number; dev?: string } | null>(null)
  const pointer = useRef({ x: 300, y: 200 })
  const wrapper = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const typing = e.target instanceof HTMLInputElement || e.target instanceof HTMLSelectElement || e.target instanceof HTMLTextAreaElement
      if (e.key.toLowerCase() === 's' && (e.ctrlKey || e.metaKey)) {
        e.preventDefault()
        if (useStore.getState().dirty) useStore.getState().save()
      } else if (!typing && e.shiftKey && e.key.toLowerCase() === 'a' && useStore.getState().meta) {
        e.preventDefault()
        const r = wrapper.current!.getBoundingClientRect()
        setMenu({ x: fit(pointer.current.x - r.left, r.width, 280), y: fit(pointer.current.y - r.top, r.height, 410) })
      }
    }
    const onMove = (e: PointerEvent) => (pointer.current = { x: e.clientX, y: e.clientY })
    window.addEventListener('keydown', onKey)
    window.addEventListener('pointermove', onMove, { capture: true })
    return () => {
      window.removeEventListener('keydown', onKey)
      window.removeEventListener('pointermove', onMove, { capture: true })
    }
  }, [])

  // Compare the graph with the real devices, shortly after each change.
  const check = useStore((s) => s.check)
  const reality = useStore((s) => Object.values(s.devices).map((d) => d.id + Object.keys(d.caps ?? {}).join()).join() + Object.values(s.coreNodes).map((n) => n.id + n.online).join())
  const content = useMemo(() => JSON.stringify([nodes.map((n) => [n.id, n.data]), edges.map((e) => e.id)]), [nodes, edges])
  useEffect(() => {
    const t = setTimeout(check, 300)
    return () => clearTimeout(t)
  }, [check, meta?.id, content, reality])

  // Frame the graph once when an automation is opened (not when blocks are added).
  useEffect(() => {
    if (!meta || fitted.current === meta.id) return
    if (nodes.length === 0) {
      fitted.current = meta.id
      return
    }
    if (initialized) {
      fitted.current = meta.id
      fitView({ padding: 0.15, maxZoom: 1 })
    }
  }, [meta, nodes.length, initialized, fitView])

  const pick = useCallback(
    ({ type, params }: Pick) => {
      if (!menu) return
      const r = wrapper.current!.getBoundingClientRect()
      const pos = screenToFlowPosition({ x: menu.x + r.left, y: menu.y + r.top })
      addBlock(type, pos.x, pos.y, params)
      setMenu(null)
    },
    [menu, addBlock, screenToFlowPosition],
  )

  if (!meta) {
    return (
      <div className="canvas empty">
        <div>
          <h1>Éditeur d’automatisations</h1>
          <p>Choisissez une automatisation à gauche, ou créez-en une.</p>
          <p className="hint">Maj+A ajoute un bloc · glisser d’un port à l’autre crée un lien · Suppr efface · Ctrl+S enregistre</p>
        </div>
      </div>
    )
  }

  return (
    <div
      className="canvas"
      ref={wrapper}
      onDragOver={(e) => {
        e.preventDefault()
        e.dataTransfer.dropEffect = 'move'
      }}
      onDrop={(e) => {
        const dev = e.dataTransfer.getData('application/ion-device')
        if (dev) {
          const r = wrapper.current!.getBoundingClientRect()
          setMenu({ x: fit(e.clientX - r.left, r.width, 280), y: fit(e.clientY - r.top, r.height, 410), dev })
          return
        }
        const type = e.dataTransfer.getData('application/ion-block')
        if (!type) return
        const pos = screenToFlowPosition({ x: e.clientX, y: e.clientY })
        addBlock(type, pos.x, pos.y)
      }}
      onMouseDown={() => setMenu(null)}
    >
      <ReactFlow
        key={meta.id}
        nodes={nodes}
        edges={edges}
        nodeTypes={nodeTypes}
        edgeTypes={edgeTypes}
        onNodesChange={onNodesChange}
        onEdgesChange={onEdgesChange}
        onConnect={connect}
        isValidConnection={isValidConnection}
        onPaneContextMenu={(e) => {
          e.preventDefault()
          const r = wrapper.current!.getBoundingClientRect()
          setMenu({ x: fit(e.clientX - r.left, r.width, 280), y: fit(e.clientY - r.top, r.height, 410) })
        }}
        deleteKeyCode={['Delete', 'Backspace']}
        className="dark"
        minZoom={0.2}
        maxZoom={2}
        snapToGrid
        snapGrid={[10, 10]}
        proOptions={{ hideAttribution: true }}
      >
        <Background variant={BackgroundVariant.Dots} gap={20} size={1.2} />
        <Controls showInteractive={false} />
        <MiniMap pannable zoomable style={{ width: 160, height: 110 }} nodeColor={(n) => categoryColor(types[(n.data as { type: string }).type]?.category)} />
      </ReactFlow>
      {menu && <AddMenu key={`${menu.x},${menu.y},${menu.dev}`} x={menu.x} y={menu.y} dev={menu.dev} onPick={pick} onClose={() => setMenu(null)} />}
    </div>
  )
}

function Shell() {
  const addBlock = useStore((s) => s.addBlock)
  const { screenToFlowPosition } = useReactFlow()

  useEffect(() => {
    const warn = (e: BeforeUnloadEvent) => {
      if (useStore.getState().dirty) e.preventDefault()
    }
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [])

  return (
    <div className="app">
      <TopBar />
      <Sidebar
        onAdd={(type) => {
          const pos = screenToFlowPosition({ x: window.innerWidth / 2, y: window.innerHeight / 2 })
          addBlock(type, pos.x, pos.y)
        }}
      />
      <main>
        <Canvas />
        <BottomPanel />
      </main>
    </div>
  )
}

export default function Automations() {
  return (
    <ReactFlowProvider>
      <Shell />
    </ReactFlowProvider>
  )
}
