import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { setupServer } from 'msw/node'
import { afterAll, afterEach, beforeAll, beforeEach, vi } from 'vitest'
import App from './app'
import { appHandlers, at, createSnapshot, MockWebSocket } from './App.test-utils'
import type { TaskView } from './types'

export const scoped = '/api/sessions/:owner'
export const right = () => within(screen.getByLabelText('会话右栏'))
export const editor = () => screen.getByRole('textbox', { name: '消息输入框' })
export const sidebar = () => within(document.querySelector<HTMLElement>('.sidebar')!)
export const row = (id: string) => document.querySelector<HTMLElement>(`.session-row[data-session-id="${id}"]`)!
export const wire = () => MockWebSocket.instances.at(-1)!
export const frame = (type: string, data: object, id?: number) => act(() =>
  wire().emit('message', { data: JSON.stringify({ type, data, id }) }))
export const openTab = (name: string | RegExp) =>
  fireEvent.click(within(screen.getByLabelText('右栏导航')).getByRole('button', { name }))
export const task = (overrides: Partial<TaskView> = {}): TaskView => ({
  id: 'audit', sessionId: 'main', title: '审计报告', mode: 'plan', status: 'running',
  displayStatus: 'running', progress: 20, createdAt: at, updatedAt: at, ...overrides,
})

export async function launch() {
  const app = render(<App />)
  await screen.findByText('主会话消息')
  return app
}

export function installAppIntegration() {
  const server = setupServer()
  beforeAll(() => {
    vi.stubGlobal('WebSocket', MockWebSocket)
    if (!HTMLElement.prototype.scrollIntoView) HTMLElement.prototype.scrollIntoView = () => {}
    server.listen({ onUnhandledFrame({ frame, defaults }) { if (frame.protocol !== 'ws') defaults.error() } })
  })
  beforeEach(() => {
    localStorage.clear()
    MockWebSocket.instances = []
  })
  afterEach(() => {
    server.resetHandlers()
    vi.restoreAllMocks()
  })
  afterAll(() => {
    server.close()
    vi.unstubAllGlobals()
  })
  return {
    server,
    useSnapshot(snapshot: ReturnType<typeof createSnapshot>, getTasks: () => TaskView[]) {
      server.use(
        ...appHandlers(snapshot),
        http.get(`${scoped}/tasks`, ({ params }) => {
          const visible = getTasks().filter(item => item.sessionId === params.owner)
          const counts = { all: visible.length, pending: 0, running: 0, failed: 0, done: 0 }
          for (const item of visible) counts[item.displayStatus] += 1
          return HttpResponse.json({ tasks: visible, counts, total: visible.length, hasMore: false })
        }),
        http.get(`${scoped}/deliverables`, () => HttpResponse.json({ groups: [], total: 0, fileCount: 0, hasMore: false })),
        http.get(`${scoped}/followups`, () => HttpResponse.json({ followups: [] })),
      )
    },
  }
}
