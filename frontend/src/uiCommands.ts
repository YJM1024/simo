import { request } from './api'
import type { RightTab } from './components'
import type { ThemePreference } from './preferences'

export type UIPage = 'chat' | 'workbench' | 'schedules' | 'team' | 'settings' | 'tools'
export type UILayout = 'default' | 'compact'

export interface UIState {
  sessionId: string
  revision: number
  theme?: ThemePreference
  themeRevision?: number
  layout?: UILayout
  changed?: 'theme' | 'layout' | 'panel' | 'page'
  panel?: RightTab
  page?: UIPage
}

function readChoice<T extends string>(value: unknown, choices: readonly T[]): T | undefined {
  return choices.find(choice => value === choice)
}

function readRevision(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0 ? value : undefined
}

export function decodeUIState(raw: unknown): UIState | null {
  if (typeof raw !== 'object' || !raw || !('sessionId' in raw) || !('revision' in raw) ||
      typeof raw.sessionId !== 'string' || !raw.sessionId) return null
  const value: Record<string, unknown> = { ...raw }
  const revision = readRevision(value.revision)
  if (revision === undefined) return null
  const themeRevision = readRevision(value.themeRevision)
  return {
    sessionId: raw.sessionId,
    revision,
    themeRevision: themeRevision !== undefined && themeRevision <= revision ? themeRevision : undefined,
    theme: readChoice(value.theme, ['light', 'dark', 'system']),
    layout: readChoice(value.layout, ['default', 'compact']),
    changed: readChoice(value.changed, ['theme', 'layout', 'panel', 'page']),
    panel: readChoice(value.panel, ['overview', 'tasks', 'deliverables']),
    page: readChoice(value.page, ['chat', 'workbench', 'schedules', 'team', 'settings', 'tools']),
  }
}

export async function getUIState(sessionId: string, signal: AbortSignal): Promise<UIState | null> {
  const url = '/api/ui/state?sessionId=' + encodeURIComponent(sessionId)
  return decodeUIState(await request(url, { signal }))
}

export function dismissedThemeRevision(sessionId: string): number | undefined {
  try {
    const stored = window.sessionStorage.getItem('simo.ui.dismissed-theme:' + sessionId)
    return stored === null ? undefined : readRevision(Number(stored))
  } catch {
    return undefined
  }
}

export function dismissThemeRevision(sessionId: string, revision: number): void {
  try {
    window.sessionStorage.setItem('simo.ui.dismissed-theme:' + sessionId, String(revision))
  } catch {
    // The current app can still keep the explicit choice in memory.
  }
}
