import { create } from 'zustand'

/** Interface themes. A theme gives a value to the CSS variables declared on
 * :root in index.css; the active one is written on <html> at run time.
 * Themes made by the user are kept in the browser (localStorage), like the
 * connection settings, and can be exported or imported as JSON. */

export type Scheme = 'dark' | 'light'
export type Theme = { id: string; name: string; scheme: Scheme; vars: Record<string, string>; builtin?: boolean }

/** Every variable a theme can set, grouped as the editor shows them. */
export const themeGroups: { title: string; vars: [string, string][] }[] = [
  {
    title: 'Interface',
    vars: [
      ['bg', 'Fond'],
      ['nav', 'Barre de navigation'],
      ['panel', 'Panneaux'],
      ['panel-2', 'Boutons et cartes'],
      ['hover', 'Survol'],
      ['selected', 'Sélection'],
      ['line', 'Bordures'],
      ['line-strong', 'Bordures au survol'],
      ['line-soft', 'Lignes discrètes'],
      ['sunken', 'Zones en creux'],
      ['field', 'Champs des blocs'],
      ['field-line', 'Bordure des champs'],
      ['tooltip', 'Infobulles des courbes'],
      ['overlay', 'Voile derrière les fenêtres'],
      ['shadow', 'Ombres'],
    ],
  },
  {
    title: 'Texte et accent',
    vars: [
      ['text', 'Texte'],
      ['text-2', 'Texte secondaire'],
      ['muted', 'Texte atténué'],
      ['accent', 'Accent'],
      ['on-accent', 'Texte sur l’accent'],
    ],
  },
  {
    title: 'États',
    vars: [
      ['ok', 'Succès'],
      ['ok-text', 'Texte de succès'],
      ['warn', 'Alerte'],
      ['warn-text', 'Texte d’alerte'],
      ['warn-bg', 'Fond d’alerte'],
      ['danger', 'Erreur'],
      ['danger-text', 'Texte d’erreur'],
      ['danger-bg', 'Fond d’erreur'],
      ['off', 'Éteint'],
      ['switch', 'Interrupteur'],
      ['switch-knob', 'Bouton de l’interrupteur'],
      ['star', 'Favori'],
    ],
  },
  {
    title: 'Éditeur d’automatisations',
    vars: [
      ['canvas', 'Fond du canevas'],
      ['canvas-dots', 'Points du canevas'],
      ['grid-line', 'Grille du tableau de bord'],
      ['node', 'Blocs'],
      ['node-border', 'Bordure des blocs'],
      ['on-category', 'Titre des blocs'],
      ['cat-trigger', 'Catégorie déclencheurs'],
      ['cat-data', 'Catégorie données'],
      ['cat-logic', 'Catégorie logique'],
      ['cat-math', 'Catégorie calcul'],
      ['cat-flow', 'Catégorie flux'],
      ['cat-action', 'Catégorie actions'],
      ['t-exec', 'Prise exécution'],
      ['t-bool', 'Prise booléen'],
      ['t-number', 'Prise nombre'],
      ['t-string', 'Prise texte'],
      ['t-any', 'Prise quelconque'],
    ],
  },
]

const dark: Record<string, string> = {
  bg: '#1d1d1f', nav: '#18181a', panel: '#262628', 'panel-2': '#2e2e31', hover: '#36363a', selected: '#33415c',
  line: '#3a3a3e', 'line-strong': '#55555a', 'line-soft': '#2c2c30', sunken: '#1f1f22', field: '#232326', 'field-line': '#45454a',
  tooltip: '#111113', overlay: 'rgba(0, 0, 0, 0.5)', shadow: 'rgba(0, 0, 0, 0.45)',
  text: '#e6e6e6', 'text-2': '#cfcfd4', muted: '#9a9aa0', accent: '#4f8ef7', 'on-accent': '#ffffff',
  ok: '#3fb950', 'ok-text': '#9fd39f', warn: '#d9a13b', 'warn-text': '#f0c674', 'warn-bg': '#8a6a1f',
  danger: '#e0574f', 'danger-text': '#ffb4ad', 'danger-bg': '#4a2523', off: '#666666', switch: '#444449', 'switch-knob': '#dddddd', star: '#e0b35a',
  canvas: '#1d1d1f', 'canvas-dots': '#3a3a3e', 'grid-line': '#2a2a2e', node: '#303033', 'node-border': '#1a1a1a', 'on-category': '#ffffff',
  'cat-trigger': '#c2453a', 'cat-data': '#3b6fd4', 'cat-logic': '#9156c9', 'cat-math': '#1d9a8a', 'cat-flow': '#6b7280', 'cat-action': '#2f9b52',
  't-exec': '#f0f0f0', 't-bool': '#cc6dd8', 't-number': '#a1a1a1', 't-string': '#6fb8e6', 't-any': '#e0b35a',
}

const light: Record<string, string> = {
  ...dark,
  bg: '#f5f5f7', nav: '#ffffff', panel: '#ffffff', 'panel-2': '#f0f0f3', hover: '#e6e6ea', selected: '#dbe6fb',
  line: '#d5d5db', 'line-strong': '#a9a9b2', 'line-soft': '#e6e6ea', sunken: '#ececef', field: '#ffffff', 'field-line': '#c8c8cf',
  tooltip: '#ffffff', overlay: 'rgba(0, 0, 0, 0.3)', shadow: 'rgba(0, 0, 0, 0.15)',
  text: '#1d1d1f', 'text-2': '#3a3a40', muted: '#6b6b73', accent: '#2f6fdf',
  ok: '#2a9d44', 'ok-text': '#1f7a35', warn: '#c98a1a', 'warn-text': '#8a5a00', 'warn-bg': '#b07d16',
  danger: '#d0443c', 'danger-text': '#b3261e', 'danger-bg': '#fde3e1', off: '#b0b0b6', switch: '#c4c4cb', 'switch-knob': '#ffffff', star: '#d49a1e',
  canvas: '#ececef', 'canvas-dots': '#c8c8cf', 'grid-line': '#e0e0e5', node: '#ffffff', 'node-border': '#c8c8cf',
  't-exec': '#3a3a40', 't-bool': '#b04fc0', 't-number': '#808088', 't-string': '#3a8fc8', 't-any': '#c9962f',
}

export const builtinThemes: Theme[] = [
  { id: 'sombre', name: 'Sombre', scheme: 'dark', builtin: true, vars: dark },
  { id: 'clair', name: 'Clair', scheme: 'light', builtin: true, vars: light },
  {
    id: 'noir',
    name: 'Noir (OLED)',
    scheme: 'dark',
    builtin: true,
    vars: {
      ...dark,
      bg: '#000000', nav: '#000000', panel: '#0c0c0d', 'panel-2': '#161618', hover: '#222225', selected: '#1f2d4a',
      line: '#26262a', 'line-strong': '#3d3d42', 'line-soft': '#18181b', sunken: '#070708', field: '#101012', 'field-line': '#303035',
      text: '#ececec', muted: '#8a8a90', accent: '#5b9aff', tooltip: '#0c0c0d',
      canvas: '#000000', 'canvas-dots': '#222226', 'grid-line': '#151518', node: '#141416', 'node-border': '#000000',
    },
  },
  {
    id: 'sepia',
    name: 'Sépia',
    scheme: 'light',
    builtin: true,
    vars: {
      ...light,
      bg: '#f4ecd8', nav: '#fbf6ea', panel: '#fbf6ea', 'panel-2': '#efe5cc', hover: '#e6dabb', selected: '#e3d2a6',
      line: '#d6c8a4', 'line-strong': '#b3a37a', 'line-soft': '#e7dcc0', sunken: '#ebe0c4', field: '#fffaf0', 'field-line': '#cdbf9b',
      tooltip: '#fffaf0', text: '#3b3022', 'text-2': '#4e4232', muted: '#7d6e58', accent: '#a0522d',
      canvas: '#efe5cc', 'canvas-dots': '#cdbf9b', 'grid-line': '#e3d7b8', node: '#fffaf0', 'node-border': '#cdbf9b',
    },
  },
]

/** Pseudo-theme that follows the system's light or dark setting. */
export const SYSTEM = 'systeme'

const KEY = 'ion.themes'
type Saved = { active: string; custom: Theme[] }

function load(): Saved {
  try {
    const s = JSON.parse(localStorage.getItem(KEY) ?? '{}')
    return { active: typeof s.active === 'string' ? s.active : 'sombre', custom: Array.isArray(s.custom) ? s.custom.filter(isTheme) : [] }
  } catch {
    return { active: 'sombre', custom: [] }
  }
}

export function isTheme(t: unknown): t is Theme {
  const x = t as Theme
  return !!x && typeof x.id === 'string' && typeof x.name === 'string' && (x.scheme === 'dark' || x.scheme === 'light') && !!x.vars && typeof x.vars === 'object'
}

const media = typeof window !== 'undefined' && window.matchMedia ? window.matchMedia('(prefers-color-scheme: light)') : undefined

/** The theme an id stands for, completed with its scheme's defaults so that
 * a theme saved before a variable existed still sets it. */
export function resolve(id: string, custom: Theme[]): Theme {
  if (id === SYSTEM) return builtinThemes[media?.matches ? 1 : 0]
  const t = builtinThemes.find((b) => b.id === id) ?? custom.find((c) => c.id === id) ?? builtinThemes[0]
  return { ...t, vars: { ...(t.scheme === 'light' ? light : dark), ...t.vars } }
}

/** Writes a theme's variables on <html>. Used for the active theme and for
 * the live preview while a theme is edited. */
export function applyVars(t: Theme) {
  const root = document.documentElement
  const base = t.scheme === 'light' ? light : dark
  for (const k of Object.keys(dark)) root.style.setProperty(`--${k}`, t.vars[k] || base[k])
  root.style.colorScheme = t.scheme
  root.dataset.scheme = t.scheme
}

type State = Saved & {
  setActive: (id: string) => void
  save: (t: Theme) => void
  remove: (id: string) => void
  /** Re-applies the active theme, e.g. after a preview is abandoned. */
  apply: () => void
}

export const useTheme = create<State>((set, get) => {
  const persist = () => {
    const { active, custom } = get()
    localStorage.setItem(KEY, JSON.stringify({ active, custom }))
  }
  const apply = () => applyVars(resolve(get().active, get().custom))
  return {
    ...load(),
    apply,
    setActive: (active) => {
      set({ active })
      persist()
      apply()
    },
    save: (t) => {
      const custom = get().custom
      const i = custom.findIndex((c) => c.id === t.id)
      set({ custom: i < 0 ? [...custom, t] : custom.map((c) => (c.id === t.id ? t : c)) })
      persist()
      apply()
    },
    remove: (id) => {
      set((s) => ({ custom: s.custom.filter((c) => c.id !== id), active: s.active === id ? 'sombre' : s.active }))
      persist()
      apply()
    },
  }
})

// Apply before the first render, and follow the system when asked to.
useTheme.getState().apply()
media?.addEventListener('change', () => {
  if (useTheme.getState().active === SYSTEM) useTheme.getState().apply()
})

/** Current value of a theme variable, for code that needs a colour rather
 * than CSS (the minimap of the editor). */
export function themeVar(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(`--${name}`).trim()
}

export function newThemeId(name: string): string {
  const slug = name
    .normalize('NFD')
    .replace(/[̀-ͯ]/g, '')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-|-$/g, '')
  return `perso-${slug || 'theme'}-${Date.now().toString(36)}`
}
