// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { connectEvents, getSpecProjection, invalidateSpecProjectionCache } from '../api'
import { OverviewContent } from './library'
import { SessionFollowups } from './SessionFollowups'
import type { Session } from '../types'

const parent: Session = {
  id: 'work',
  parentId: 'main',
  title: '预算核查',
  createdAt: 1,
  archived: false,
  pinned: false,
}
const ref = {
  id: 'followup-1',
  sourceSessionId: 'work',
  sourceMessageId: 'message-7',
  sourceTaskId: 'task-3',
  childSessionId: 'audit',
  taskId: 'task-4',
  status: 'active',
  title: '差额核查',
  summary: '凭证 HT-4827',
}
const empty = { total: 0, items: [], hasMore: false }

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  invalidateSpecProjectionCache()
})

it('后端结构化目标与条目可展示，ETag 命中保留同一份已解析数据，同时兼容旧文本值', async () => {
  const payload = {
    sessionId: 'work',
    status: 'active',
    revision: 2,
    updatedAt: 1,
    goal: { text: '核查差额', achieved: false },
    constraints: [{ id: 'c', text: '仅使用批准记录' }],
    inputs: ['预算表'],
    tasks: { done: empty, running: empty, pending: empty },
    pendingConfirmations: { total: 0 },
    deliverables: empty,
  }
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(Response.json(payload, { headers: { ETag: '"example"' } }))
    .mockResolvedValueOnce(new Response(null, { status: 304 }))
    .mockResolvedValueOnce(Response.json({ ...payload, goal: '旧目标', constraints: ['旧约束'] }))
  vi.stubGlobal('fetch', fetch)
  const load = () => getSpecProjection('work', 3)
  const first = await load()
  render(<OverviewContent session={parent} projection={first.projection} loading={false} />)
  expect(screen.getByText('核查差额')).toBeTruthy()
  expect(screen.getByText('仅使用批准记录 · 预算表')).toBeTruthy()
  const same = await load()
  expect(same.notModified).toBe(true)
  expect(same.projection).toBe(first.projection)
  expect(fetch.mock.calls[1][1].headers['If-None-Match']).toBe('"example"')
  const legacy = await load()
  expect(legacy.projection?.goal).toBe('旧目标')
  expect(legacy.projection?.constraints).toEqual(['旧约束'])
})

it('在实际工作会话中展示授权关系，来源与跟进链接定位各自会话里的消息和任务', async () => {
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(Response.json({ followups: [ref] }))
    .mockResolvedValueOnce(
      Response.json({
        followups: [{ ...ref, status: 'rejected', childSessionId: '', taskId: '', sourceTaskId: '' }],
      })
    )
    .mockResolvedValueOnce(Response.json({ followups: [] }))
  vi.stubGlobal('fetch', fetch)
  const navigate = vi.fn()
  const panel = (revision: number) => (
    <SessionFollowups sessionId="work" revision={revision} onNavigate={navigate} />
  )
  const view = render(panel(1))
  expect(await screen.findByText('凭证 HT-4827')).toBeTruthy()
  expect(fetch.mock.calls[0][0]).toBe('/api/sessions/work/followups')
  fireEvent.click(screen.getByRole('button', { name: '来源消息' }))
  fireEvent.click(screen.getByRole('button', { name: '来源任务' }))
  fireEvent.click(screen.getByRole('button', { name: '跟进任务' }))
  expect(navigate.mock.calls).toEqual([
    [{ sessionId: 'work', messageId: 'message-7' }],
    [{ sessionId: 'work', taskId: 'task-3' }],
    [{ sessionId: 'audit', taskId: 'task-4' }],
  ])
  view.rerender(panel(2))
  expect(await screen.findByText(/已拒绝/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: '跟进任务' })).toBeNull()
  view.rerender(panel(3))
  await act(async () => {})
  expect(screen.queryByRole('region', { name: '跟进事项' })).toBeNull()
})

it('切会话时即使旧响应最后返回也不显示旧关系，读取失败后可重试', async () => {
  let release!: (result: Response) => void
  const stale = new Promise<Response>((resolve) => {
    release = resolve
  })
  const fetch = vi
    .fn()
    .mockReturnValueOnce(stale)
    .mockResolvedValueOnce(new Response(null, { status: 500 }))
    .mockResolvedValueOnce(
      Response.json({
        followups: [
          {
            ...ref,
            sourceSessionId: 'work/new',
            status: 'pending',
            title: '新会话的事项',
            taskId: undefined,
            sourceMessageId: undefined,
          },
        ],
      })
    )
  vi.stubGlobal('fetch', fetch)
  const navigate = vi.fn()
  const panel = (id: string) => <SessionFollowups key={id} sessionId={id} revision={0} onNavigate={navigate} />
  const view = render(panel('stale'))
  view.rerender(panel('work/new'))
  expect(await screen.findByRole('alert')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  expect(await screen.findByText('新会话的事项')).toBeTruthy()
  expect(fetch.mock.calls[2][0]).toBe('/api/sessions/work%2Fnew/followups')
  await act(async () => {
    release(Response.json({ followups: [{ ...ref, title: '上个会话的事项' }] }))
  })
  expect(screen.queryByText('上个会话的事项')).toBeNull()
  expect(screen.getByText(/待确认/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '跟进会话' }))
  expect(navigate).toHaveBeenCalledWith({ sessionId: 'audit', taskId: undefined })
})

it('无任务 id 的跟进事件向参与会话传递来源，不把消息正文带入会话', () => {
  let socket: EventTarget
  class BrowserSocket extends EventTarget {
    constructor() {
      super()
      socket = this
    }
    close() {}
  }
  vi.stubGlobal('WebSocket', BrowserSocket)
  const onEvent = vi.fn(),
    onDelta = vi.fn()
  const events = connectEvents('work', { onDelta, onEvent, onStatus: vi.fn() })
  const data = { sourceSessionId: 'work', childSessionId: 'audit' }
  socket!.dispatchEvent(
    new MessageEvent('message', { data: JSON.stringify({ type: 'followup.updated', id: 81, data }) })
  )
  socket!.dispatchEvent(
    new MessageEvent('message', { data: JSON.stringify({ type: 'followup.updated', id: 82, data: {} }) })
  )
  expect(onEvent.mock.calls).toEqual([[{ type: 'followup.updated', id: 'work', eventId: 81, data }]])
  expect(onDelta).not.toHaveBeenCalled()
  events.close()
})
