import { BaseEdge, getBezierPath, type EdgeProps } from '@xyflow/react'
import type { LinkEdge } from '../store'

export default function TypedEdge(props: EdgeProps<LinkEdge>) {
  const [path] = getBezierPath(props)
  const t = props.data?.portType ?? 'any'
  return <BaseEdge id={props.id} path={path} className={`wire t-${t}${props.selected ? ' selected' : ''}`} />
}
