import { afterAll, afterEach, beforeAll, beforeEach, expect, it } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { setupServer } from 'msw/node'
import { ToolsCapabilities } from './SystemConsole'

const server = setupServer()
const toolId = 'mcp.acceptance-echo.echo'
const echo = { id: toolId, name: 'Acceptance echo', kind: 'mcp', enabled: true, available: true }
const unfiltered = [
  { id: 'actions_describe', name: 'Describe actions', kind: 'builtin', enabled: true, available: true },
  { id: 'skills', name: 'Skills inventory', kind: 'skill', enabled: true, available: true },
]

beforeAll(() => server.listen())
beforeEach(() => localStorage.clear())
afterEach(() => server.resetHandlers())
afterAll(() => server.close())

it('keeps the exact MCP search when an earlier refresh POST sends its unfiltered page last', async () => {
  let finishScan!: () => void
  const scanResponse = new Promise<void>(resolve => { finishScan = resolve })
  let scanReceived = false
  const requests: string[] = []
  server.use(
    http.get('/api/capabilities', ({ request }) => {
      const query = new URL(request.url).searchParams.get('q')
      requests.push(`GET ${query ?? ''}`)
      return HttpResponse.json({ capabilities: query === toolId ? [echo] : unfiltered })
    }),
    http.post('/api/capabilities/refresh', async () => {
      scanReceived = true
      await scanResponse
      requests.push('POST response: unfiltered')
      return HttpResponse.json({ capabilities: unfiltered })
    }),
    http.get('/api/approvals', ({ request }) => {
      requests.push(`approvals ${new URL(request.url).searchParams.get('sessionId')}`)
      return HttpResponse.json({ approvals: [] })
    }),
    http.get('/api/capabilities/mcp', () => HttpResponse.json({ servers: [] })),
  )

  render(<ToolsCapabilities />)
  await screen.findByText('Describe actions')
  const session = screen.getByLabelText('作用会话')
  fireEvent.click(screen.getByRole('button', { name: '刷新能力目录' }))
  try {
    await waitFor(() => expect(scanReceived).toBe(true))
    fireEvent.change(session, { target: { value: 'session-p9' } })
    const search = screen.getByLabelText('搜索能力')
    fireEvent.change(search, { target: { value: toolId } })
    fireEvent.click(screen.getByRole('button', { name: /^搜索$/ }))
    // The current search has applied while the older scan response stays withheld.
    await waitFor(() => expect(screen.getByRole('heading', { name: /能力清单/ })).toHaveTextContent('1 项'))
    expect(requests).toContain(`GET ${toolId}`)
  } finally {
    finishScan()
  }

  await screen.findByText('能力清单已从本机服务刷新')
  expect(requests.indexOf(`GET ${toolId}`)).toBeLessThan(requests.indexOf('POST response: unfiltered'))
  expect(screen.getByLabelText('搜索能力')).toHaveValue(toolId)
  expect(session).toHaveValue('session-p9')
  expect(requests.slice(2).filter(entry => entry.startsWith('approvals'))).not.toContain('approvals main')
  expect(screen.getByText(toolId)).toBeVisible()
  expect(screen.queryByText('Describe actions')).toBeNull()
})

it('retries a failed scan with the selected scope, search and capability type intact', async () => {
  const requests: string[] = []
  let scans = 0
  server.use(
    http.get('/api/capabilities', ({ request }) => {
      const query = new URL(request.url).searchParams.get('q')
      requests.push(`GET ${query ?? ''}`)
      return HttpResponse.json({ capabilities: query === toolId ? [echo] : unfiltered })
    }),
    http.post('/api/capabilities/refresh', () => {
      requests.push('POST scan')
      return ++scans === 1 ? HttpResponse.json({}, { status: 500 }) : HttpResponse.json({ capabilities: unfiltered })
    }),
    http.get('/api/approvals', ({ request }) => {
      requests.push(`approvals ${new URL(request.url).searchParams.get('sessionId')}`)
      return HttpResponse.json({ approvals: [] })
    }),
    http.get('/api/capabilities/mcp', () => HttpResponse.json({ servers: [] })),
  )

  render(<ToolsCapabilities />)
  await screen.findByText('Describe actions')
  const session = screen.getByLabelText('作用会话')
  fireEvent.change(session, { target: { value: 'session-p9' } })
  const search = screen.getByLabelText('搜索能力')
  fireEvent.change(search, { target: { value: toolId } })
  fireEvent.keyDown(search, { key: 'Enter' })
  await screen.findByText(toolId)
  fireEvent.click(screen.getByRole('button', { name: /^mcp$/ }))

  fireEvent.click(screen.getByRole('button', { name: '刷新能力目录' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('请求失败（500）')
  expect(screen.queryByText(toolId)).toBeNull()
  expect(search).toHaveValue(toolId)
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  expect(await screen.findByText(toolId)).toBeVisible()
  expect(screen.queryByRole('alert')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: '刷新能力目录' }))
  await screen.findByText('能力清单已从本机服务刷新')
  expect(screen.getByText(toolId)).toBeVisible()
  expect(screen.getByRole('button', { name: /^mcp$/ })).toHaveClass('active')
  expect(session).toHaveValue('session-p9')
  const firstScan = requests.indexOf('POST scan')
  const secondScan = requests.lastIndexOf('POST scan')
  const reconciledReads = [`GET ${toolId}`, 'approvals session-p9'].sort()
  expect(requests.slice(firstScan + 1, secondScan).sort()).toEqual(reconciledReads)
  expect(requests.slice(secondScan + 1).sort()).toEqual(reconciledReads)
})

it('keeps the later connection check feedback after an earlier scan returns', async () => {
  let finishScan!: () => void
  const pendingScan = new Promise<void>(resolve => { finishScan = resolve })
  let current = { id: 'acceptance-echo', name: echo.name, transport: 'stdio', enabled: true, available: false, toolCount: 0 }
  const calls: string[] = []
  server.use(
    http.get('/api/capabilities', () => HttpResponse.json({ capabilities: [echo] })),
    http.post('/api/capabilities/refresh', async () => {
      calls.push('scan requested')
      await pendingScan
      calls.push('scan returned')
      return HttpResponse.json({ capabilities: [echo] })
    }),
    http.get('/api/approvals', () => HttpResponse.json({ approvals: [] })),
    http.get('/api/capabilities/mcp', () => HttpResponse.json({ servers: [current] })),
    http.post('/api/capabilities/mcp/acceptance-echo/check', () => {
      calls.push('check returned')
      current = { ...current, available: true, toolCount: 1 }
      return HttpResponse.json({ server: current })
    }),
  )

  render(<ToolsCapabilities />)
  await screen.findByText('stdio · 0 个工具')
  fireEvent.click(screen.getByRole('button', { name: '刷新能力目录' }))
  try {
    await waitFor(() => expect(calls).toEqual(['scan requested']))
    fireEvent.click(screen.getByRole('button', { name: '检查连接' }))
    expect(await screen.findByText('连接检查已完成')).toBeVisible()
    expect(await screen.findByText('stdio · 1 个工具')).toBeVisible()
  } finally {
    finishScan()
  }

  expect(await screen.findByRole('button', { name: '刷新能力目录' })).toBeEnabled()
  expect(calls).toEqual(['scan requested', 'check returned', 'scan returned'])
  expect(screen.getByText('连接检查已完成')).toBeVisible()
  expect(screen.queryByText('能力清单已从本机服务刷新')).toBeNull()
  expect(screen.getByText('stdio · 1 个工具')).toBeVisible()
})
