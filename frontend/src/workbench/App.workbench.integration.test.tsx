import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeAll, beforeEach, afterAll, afterEach, expect, it, vi } from 'vitest'
import { http, HttpResponse } from 'msw'
import { setupServer } from 'msw/node'
import App from '../app'
import { appHandlers, createSnapshot, MockWebSocket } from '../App.test-utils'
import { invalidateSessionListCache } from '../api'

const server = setupServer()
const rangeCalls: string[] = []
let snap = createSnapshot()
beforeAll(() => {
  vi.stubGlobal('WebSocket', MockWebSocket)
  server.listen({
    onUnhandledFrame() {
      /* Optional feature requests are outside this workbench scenario. */
    },
  })
})
beforeEach(() => {
  localStorage.clear()
  invalidateSessionListCache()
  snap = createSnapshot()
  rangeCalls.length = 0
  server.use(
    ...appHandlers(snap),
    http.get('/api/metrics', ({ request }) => {
      const range = new URL(request.url).searchParams.get('range')!
      rangeCalls.push(range)
      return HttpResponse.json({
        range,
        timezone: 'Asia/Shanghai',
        from: Date.UTC(2026, 1, 1),
        to: Date.UTC(2026, 1, 28),
        totals: { turns: 0, messages: 0, tasks: 0 },
      })
    }),
    http.get('/api/views', () => HttpResponse.json({ views: [] })),
    http.get('/api/sessions/:id/followups', () => HttpResponse.json({ followups: [], items: [] })),
    http.get('/api/sessions/:id/tasks', () =>
      HttpResponse.json({ tasks: [], counts: {}, total: 0, hasMore: false })
    )
  )
})
afterEach(() => {
  server.resetHandlers()
  vi.restoreAllMocks()
})
afterAll(() => {
  server.close()
  vi.unstubAllGlobals()
})
const nav = () => within(screen.getByRole('navigation', { name: '页面' }))
it('主导航提供当前域入口，统计与窗口一致，点击最近活动打开对应会话', async () => {
  render(<App />)
  await screen.findByText('主会话消息')
  expect(nav().getAllByRole('button')).toHaveLength(6)
  for (const label of ['对话', '工作台', '调度', '团队与智能体', '工具与能力', '设置与系统']) {
    expect(nav().getByRole('button', { name: label })).toBeVisible()
  }
  fireEvent.click(nav().getByRole('button', { name: '工作台' }))
  const wb = within(await screen.findByRole('region', { name: '工作台' }))
  await wb.findByText('消息 2 条 · 任务 0 个')
  await wb.findByText('当前会话还没有自定义视图。')
  await wb.findByText('暂无交付物')
  fireEvent.click(wb.getByRole('button', { name: '30天' }))
  await waitFor(() => expect(rangeCalls).toContain('30d'))
  fireEvent.click(wb.getByRole('button', { name: /会话\s*子会话/ }))
  await screen.findByText('子会话消息')
  expect(nav().getByRole('button', { name: '对话' }).className).toContain('is-active')
})
it('统计接口失败时导航、独立交付物和自定义视图仍可用，点击重试恢复真实数字', async () => {
  snap.statsFail = true
  render(<App />)
  await screen.findByText('主会话消息')
  fireEvent.click(nav().getByRole('button', { name: '工作台' }))
  const failure = await screen.findByText('工作台加载失败')
  expect(screen.queryByText('暂无统计数据')).toBeNull()
  expect(await screen.findByText('暂无交付物')).toBeTruthy()
  snap.statsFail = false
  fireEvent.click(within(failure.parentElement!).getByRole('button', { name: '重试' }))
  await screen.findByText('消息 2 条 · 任务 0 个')
  fireEvent.click(screen.getByRole('button', { name: '用对话设计' }))
  const input = await screen.findByRole('textbox', { name: '消息输入框' })
  await waitFor(() => expect((input as HTMLTextAreaElement).value).toContain('请为当前会话创建'))
})
