import { afterEach, expect, it, vi } from 'vitest'
import { applyPreferences, readPreferences, resetTransientPreferences, savePreferences, savePreferencesWithStatus } from './preferences'

afterEach(() => {
  resetTransientPreferences()
  localStorage.clear()
  document.documentElement.removeAttribute('data-theme')
  document.documentElement.removeAttribute('lang')
  vi.unstubAllGlobals()
})

it('keeps a live preference when storage is denied and reports persistence accurately', () => {
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('blocked') })
  const result = savePreferencesWithStatus({ theme: 'dark', language: 'en-US' })
  expect(result.persisted).toBe(false)
  expect(result.preferences).toEqual({ theme: 'dark', language: 'en-US' })
  expect(readPreferences()).toEqual({ theme: 'dark', language: 'en-US' })
  expect(document.documentElement.dataset.theme).toBe('dark')
  expect(document.documentElement.lang).toBe('en-US')
})

it('persists language and theme selections and reapplies them to the document on startup', () => {
  const change = vi.fn()
  window.addEventListener('simo-preferences-change', change)
  savePreferences({ theme: 'dark', language: 'en-US' })
  expect(readPreferences()).toEqual({ theme: 'dark', language: 'en-US' })
  expect(document.documentElement.dataset.theme).toBe('dark')
  expect(document.documentElement.lang).toBe('en-US')
  expect(change).toHaveBeenCalledTimes(1)

  document.documentElement.dataset.theme = 'light'
  document.documentElement.lang = 'zh-CN'
  applyPreferences(readPreferences())
  expect(document.documentElement.dataset.theme).toBe('dark')
  expect(document.documentElement.lang).toBe('en-US')
  window.removeEventListener('simo-preferences-change', change)
})

it('resolves system theme from the live OS preference', () => {
  vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: true })))
  savePreferences({ theme: 'system' })
  expect(document.documentElement.dataset.theme).toBe('dark')
  vi.mocked(window.matchMedia).mockReturnValue({ matches: false } as MediaQueryList)
  applyPreferences(readPreferences())
  expect(document.documentElement.dataset.theme).toBe('light')
})

it('localizes the top-level navigation while keeping every destination actionable', async () => {
  const { fireEvent, render, screen } = await import('@testing-library/react')
  const { Segmented } = await import('./components/library')
  savePreferences({ language: 'en-US' })
  const destination = vi.fn()
  render(<Segmented value="settings" onChange={destination} />)
  expect(screen.getByRole('navigation', { name: 'Pages' })).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Tools & capabilities' }))
  expect(destination).toHaveBeenCalledWith('tools')
  expect(screen.getByRole('button', { name: 'Chat' })).toBeVisible()
})
