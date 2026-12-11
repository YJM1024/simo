import { useSyncExternalStore } from 'react'

export type ThemePreference = 'light' | 'dark' | 'system'
export type LanguagePreference = 'zh-CN' | 'en-US'
export type AppPreferences = { theme: ThemePreference; language: LanguagePreference }

export const PREFERENCE_KEY = 'simo.preferences'
const DEFAULTS: AppPreferences = { theme: 'light', language: 'zh-CN' }
const DEFAULT_SNAPSHOT = JSON.stringify(DEFAULTS)
const CHANGE_EVENT = 'simo-preferences-change'
let transientSnapshot: string | null = null

function valid(value: unknown): AppPreferences {
  if (!value || typeof value !== 'object') return DEFAULTS
  const record = value as Record<string, unknown>
  return {
    theme: record.theme === 'dark' || record.theme === 'system' ? record.theme : 'light',
    language: record.language === 'en-US' ? 'en-US' : 'zh-CN',
  }
}

export function readPreferences(): AppPreferences {
  if (transientSnapshot) {
    try { return valid(JSON.parse(transientSnapshot)) } catch { return DEFAULTS }
  }
  try { return valid(JSON.parse(window.localStorage.getItem(PREFERENCE_KEY) || DEFAULT_SNAPSHOT)) }
  catch { return DEFAULTS }
}

function getSnapshot(): string {
  if (transientSnapshot) return transientSnapshot
  try { return window.localStorage.getItem(PREFERENCE_KEY) || DEFAULT_SNAPSHOT }
  catch { return DEFAULT_SNAPSHOT }
}

function subscribe(listener: () => void): () => void {
  window.addEventListener(CHANGE_EVENT, listener)
  window.addEventListener('storage', listener)
  return () => {
    window.removeEventListener(CHANGE_EVENT, listener)
    window.removeEventListener('storage', listener)
  }
}

export function useAppPreferences(): AppPreferences {
  const snapshot = useSyncExternalStore(subscribe, getSnapshot, () => DEFAULT_SNAPSHOT)
  try { return valid(JSON.parse(snapshot)) } catch { return DEFAULTS }
}

export function savePreferences(patch: Partial<AppPreferences>): AppPreferences {
  return savePreferencesWithStatus(patch).preferences
}

export function savePreferencesWithStatus(patch: Partial<AppPreferences>): { preferences: AppPreferences; persisted: boolean } {
  const next = { ...readPreferences(), ...patch }
  const snapshot = JSON.stringify(next)
  let persisted = true
  try {
    window.localStorage.setItem(PREFERENCE_KEY, snapshot)
    transientSnapshot = null
  } catch {
    persisted = false
    transientSnapshot = snapshot
  }
  window.dispatchEvent(new Event(CHANGE_EVENT))
  applyPreferences(next)
  return { preferences: next, persisted }
}

export function resetTransientPreferences(): void { transientSnapshot = null }

export function applyPreferences(prefs = readPreferences()): void {
  const dark = prefs.theme === 'dark' || (prefs.theme === 'system' && window.matchMedia?.('(prefers-color-scheme: dark)').matches)
  document.documentElement.dataset.theme = dark ? 'dark' : 'light'
  document.documentElement.lang = prefs.language
}

export function preferenceText(key: string, language: LanguagePreference): string {
  const translations: Record<string, string> = {
    '对话': 'Chat', '工作台': 'Workbench', '调度': 'Schedules', '团队与智能体': 'Teams & agents', '工具与能力': 'Tools & capabilities', '设置与系统': 'Settings & system',
    '模型与权限': 'Model & permissions', '外观与快捷键': 'Appearance & shortcuts', '数据与能力': 'Data & capabilities', '安全与备份': 'Security & backups', '运维与安装': 'Operations & install',
  }
  return language === 'en-US' ? (translations[key] ?? key) : key
}
