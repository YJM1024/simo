import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import App from '../app'
import { createSnapshot, projection } from '../App.test-utils'
import { savePreferences } from '../preferences'

const sources = vi.hoisted(() => ({ stats: vi.fn(), metrics: vi.fn(), sessions: vi.fn(), messages: vi.fn() }))
vi.mock('../api', async (original) => ({
  ...(await original<typeof import('../api')>()),
  listSessions: sources.sessions,
  listMessages: sources.messages,
  getStats: sources.stats,
  getMetrics: sources.metrics,
  connectEvents: () => ({ close() {}, subscribe() {} }),
  getPermissions: async () => ({ permissions: null }),
  getSpecProjection: async (id: string) => ({ projection: projection(id) }),
  peekSpecProjection: () => undefined,
  markSessionRead: async () => ({}),
  listSessionTasks: async () => ({ tasks: [], counts: {}, total: 0 }),
  getSessionDeliverables: async () => ({ groups: [], total: 0, fileCount: 0 }),
}))
vi.mock('../components/WorkbenchDeliverables', () => ({
  WorkbenchDeliverables: () => <section aria-label="交付物" />,
}))
vi.mock('./CustomViews', () => ({
  CustomViews: ({ sessionId, goToChat }: { sessionId: string; goToChat: (s: string) => void }) => (
    <button onClick={() => goToChat('会话 ' + sessionId + ' 的新视图')}>设计会话视图</button>
  ),
}))
beforeEach(() => {
  localStorage.clear()
  vi.clearAllMocks()
  const snap = createSnapshot()
  sources.sessions.mockResolvedValue({ tree: snap.tree })
  sources.messages.mockImplementation(async (id: string) => ({ messages: snap.messages[id] ?? [] }))
  sources.metrics.mockImplementation(async (range: string) => ({
    range,
    timezone: 'Asia/Shanghai',
    from: 0,
    to: 100,
    totals: { turns: 0, tasks: 0, messages: 0 },
  }))
  sources.stats.mockResolvedValue({
    buckets: [{ label: '2026-11-27', messages: 4, tokens: 20, tasks: 2 }],
    totals: { messages: 0, tasks: 0, tokens: 0 },
  })
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(JSON.stringify({ items: [], followups: [] })))
  )
})
afterEach(() => vi.unstubAllGlobals())
it('工作台入口使用统计源与会话树，打开后保留原会话和待编辑文字', async () => {
  render(<App />)
  await screen.findByText('主会话消息')
  fireEvent.click(screen.getByRole('button', { name: '工作台' }))
  await screen.findByText('消息 4 条 · 任务 2 个')
  fireEvent.click(screen.getByRole('button', { name: '30天' }))
  await waitFor(() => expect(sources.metrics).toHaveBeenCalledWith('30d'))
  fireEvent.click(screen.getByRole('button', { name: '设计会话视图' }))
  const composer = await screen.findByRole('textbox', { name: '消息输入框' })
  expect((composer as HTMLTextAreaElement).value).toBe('会话 main 的新视图')
})
it('English primary controls remain usable and the chat draft survives switching top-level pages', async () => {
  savePreferences({ language: 'en-US' })
  render(<App />)
  const composer = await screen.findByRole('textbox', { name: 'Message input' })
  fireEvent.change(composer, { target: { value: 'Preserve this draft 司墨' } })
  fireEvent.click(screen.getByRole('button', { name: /^Workbench$/ }))
  await screen.findByRole('region', { name: 'Metrics dashboard' })
  expect(screen.getByRole('button', { name: 'Refresh metrics' })).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: /^Chat$/ }))
  expect(await screen.findByRole('textbox', { name: 'Message input' })).toHaveValue('Preserve this draft 司墨')
})
it('单独重试失败来源，不重复打开会话或提交任务', async () => {
  sources.stats.mockRejectedValue(new Error('统计读取失败'))
  sources.metrics.mockRejectedValue(new Error('指标读取失败'))
  render(<App />)
  await screen.findByText('主会话消息')
  fireEvent.click(screen.getByRole('button', { name: '工作台' }))
  const failure = await screen.findByText('工作台加载失败')
  expect(screen.queryByText('暂无统计数据')).toBeNull()
  sources.stats.mockResolvedValue({ buckets: [], totals: { messages: 0, tokens: 0, tasks: 0 } })
  fireEvent.click(failure.parentElement!.querySelector('button')!)
  await screen.findByText('暂无统计数据')
  sources.metrics.mockResolvedValue({
    range: '7d',
    timezone: '本地',
    from: 0,
    to: 1,
    totals: { messages: 0, turns: 0, tasks: 0 },
  })
  const metrics = screen.getByRole('region', { name: '指标仪表盘' })
  fireEvent.click(
    metrics.querySelector('.state button') ||
      Array.from(metrics.querySelectorAll('button')).find((b) => b.textContent === '重试')!
  )
  await waitFor(() => expect(sources.metrics).toHaveBeenCalledTimes(2))
})
