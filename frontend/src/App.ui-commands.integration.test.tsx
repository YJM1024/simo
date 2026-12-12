import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { afterEach, beforeEach, expect, it } from 'vitest'
import { createSnapshot } from './App.test-utils'
import { frame, installAppIntegration, launch, row } from './App.integration.test-utils'
import { PREFERENCE_KEY } from './preferences'
import type { UIState } from './uiCommands'

const { server, useSnapshot } = installAppIntegration()
const nav = () => within(screen.getByRole('navigation', { name: '页面' }))
const inspector = () => document.querySelector('aside.inspector')
const surface = () => screen.getByRole('region', { name: '当前会话消息' })
const theme = () => document.documentElement.dataset.theme

beforeEach(() => {
  sessionStorage.clear()
  useSnapshot(createSnapshot(), () => [])
})
afterEach(() => {
  sessionStorage.clear()
  delete document.documentElement.dataset.theme
})

it('旧会话的界面命令和迟到的HTTP不会覆盖已由当前会话应用的真实主题与布局', async () => {
  let releaseRead!: () => void
  const readGate = new Promise<void>(resolve => { releaseRead = resolve })
  let held = false
  let delivered = false
  server.use(http.get('/api/ui/state', async ({ request }) => {
    const id = new URL(request.url).searchParams.get('sessionId')
    if (id === 'main' && !held) {
      held = true
      await readGate
      delivered = true
      return HttpResponse.json({ sessionId: 'main', revision: 1, theme: 'light', themeRevision: 1, layout: 'default' })
    }
    return HttpResponse.json({ sessionId: id, revision: 0 })
  }))

  await launch()
  await waitFor(() => expect(held).toBe(true))
  try {
    frame('ui.state.changed', { sessionId: 'child', revision: 20, theme: 'dark', themeRevision: 20, changed: 'theme' })
    expect(theme()).toBe('light')
    frame('ui.state.changed', { sessionId: 'main', revision: 2, theme: 'dark', themeRevision: 2, layout: 'compact', changed: 'theme' })
    expect(theme()).toBe('dark')
    expect(surface()).toHaveClass('is-compact')
    expect(localStorage.getItem(PREFERENCE_KEY)).toBeNull()
  } finally {
    await act(async () => { releaseRead() })
  }
  await waitFor(() => expect(delivered).toBe(true))
  expect(theme()).toBe('dark')
  expect(surface()).toHaveClass('is-compact')

  fireEvent.click(row('child'))
  await screen.findByText('子会话消息')
  expect(theme()).toBe('light')
  expect(surface()).not.toHaveClass('is-compact')
  frame('ui.state.changed', { sessionId: 'main', revision: 3, changed: 'page', page: 'settings' })
  expect(nav().getByRole('button', { name: '对话' })).toHaveClass('is-active')
})

it('仅执行最新实时切页和面板指令，手动主题接管后同版本不会再覆盖', async () => {
  let main: UIState = { sessionId: 'main', revision: 5, theme: 'dark', themeRevision: 5 }
  let observedMainReads = 0
  server.use(
    http.get('/api/ui/state', ({ request }) => {
      const id = new URL(request.url).searchParams.get('sessionId')
      if (id === 'main') observedMainReads++
      return HttpResponse.json(id === 'main' ? main : { sessionId: id, revision: 0 })
    }),
    http.get('/api/settings/model', () => HttpResponse.json({ model: null })),
    http.get('/api/system/info', () => HttpResponse.json({})),
    http.get('/api/system/backups', () => HttpResponse.json({ backups: [] })),
  )
  function ui(payload: Omit<UIState, 'sessionId' | 'theme' | 'themeRevision'>): void {
    main = { ...main, revision: payload.revision }
    frame('ui.state.changed', { ...main, ...payload })
  }
  await launch()
  await waitFor(() => expect(theme()).toBe('dark'))
  expect(inspector()).toHaveAttribute('data-tab', 'overview')

  ui({ revision: 6, changed: 'panel', panel: 'deliverables' })
  expect(inspector()).toHaveAttribute('data-tab', 'deliverables')
  expect(inspector()).toHaveAttribute('data-collapsed', 'false')
  ui({ revision: 7, changed: 'panel', panel: 'deliverables' })
  expect(inspector()).toHaveAttribute('data-collapsed', 'true')
  ui({ revision: 7, changed: 'panel', panel: 'deliverables' })
  expect(inspector()).toHaveAttribute('data-collapsed', 'true')

  ui({ revision: 8, changed: 'page', page: 'settings' })
  await screen.findByRole('heading', { name: '设置与系统' })
  fireEvent.click(screen.getByRole('button', { name: '外观与快捷键' }))
  const manual = await screen.findByLabelText('主题')
  expect(manual).toHaveValue('dark')
  fireEvent.change(manual, { target: { value: 'light' } })
  await waitFor(() => expect(theme()).toBe('light'))

  fireEvent.click(row('child'))
  await waitFor(() => expect(row('child')).toHaveAttribute('aria-current', 'page'))
  fireEvent.click(row('main'))
  await waitFor(() => expect(observedMainReads).toBeGreaterThan(1))
  expect(await screen.findByLabelText('主题')).toHaveValue('light')
  expect(theme()).toBe('light')

  main = { sessionId: 'main', revision: 9, theme: 'dark', themeRevision: 9 }
  frame('ui.state.changed', { ...main, changed: 'theme' })
  await waitFor(() => expect(theme()).toBe('dark'))
  expect(await screen.findByLabelText('主题')).toHaveValue('dark')
})
