import { useEffect, useRef, useState } from 'react'

export type Choice = { value: string; label: string; count?: number }

/**
 * Drop-down list with check boxes. An empty selection means « all ».
 * The button sums up the choice: the « all » label, one or two labels, or a count.
 */
export default function MultiSelect({
  choices,
  selected,
  onChange,
  all,
  plural,
  label,
}: {
  choices: Choice[]
  selected: string[]
  onChange: (v: string[]) => void
  /** Shown when nothing is ticked, e.g. « Toutes les pièces ». */
  all: string
  /** Noun used past two ticks, e.g. « pièces ». */
  plural: string
  label: string
}) {
  const [open, setOpen] = useState(false)
  const box = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!open) return
    const out = (e: MouseEvent) => !box.current?.contains(e.target as Node) && setOpen(false)
    const esc = (e: KeyboardEvent) => e.key === 'Escape' && setOpen(false)
    document.addEventListener('mousedown', out)
    document.addEventListener('keydown', esc)
    return () => {
      document.removeEventListener('mousedown', out)
      document.removeEventListener('keydown', esc)
    }
  }, [open])

  const picked = choices.filter((c) => selected.includes(c.value))
  const summary = picked.length === 0 ? all : picked.length <= 2 ? picked.map((c) => c.label).join(', ') : `${picked.length} ${plural}`
  const toggle = (v: string) => onChange(selected.includes(v) ? selected.filter((x) => x !== v) : [...selected, v])

  return (
    <div className="multi" ref={box}>
      <button type="button" className={`multi-btn ${picked.length ? 'on' : ''}`} aria-label={label} aria-expanded={open} onClick={() => setOpen(!open)}>
        <span className="grow">{summary}</span>
        <span className="caret">▾</span>
      </button>
      {open && (
        <div className="multi-pop" role="listbox" aria-multiselectable="true" aria-label={label}>
          <label className="multi-opt">
            <input type="checkbox" checked={selected.length === 0} onChange={() => onChange([])} />
            <span className="grow">{all}</span>
          </label>
          {choices.map((c) => (
            <label key={c.value} className="multi-opt">
              <input type="checkbox" checked={selected.includes(c.value)} onChange={() => toggle(c.value)} />
              <span className="grow">{c.label}</span>
              {c.count !== undefined && <span className="count">{c.count}</span>}
            </label>
          ))}
        </div>
      )}
    </div>
  )
}
