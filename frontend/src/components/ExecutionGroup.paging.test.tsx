import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ExecutionGroup } from './library'
import { request } from '../api'
vi.mock('../api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../api')>()),
  request: vi.fn(),
}))

const page = Array.from({ length: 50 }, (_, i) => ({ id: 't' + i, title: '工作' + i, updatedAt: 0 }))
const view = (owner: string, rows = page, total = 60) => (
  <ExecutionGroup
    sessionId={owner}
    title="已完成"
    tone="done"
    defaultCount={3}
    tasks={rows}
    total={total}
    emptyTitle="暂无任务"
    emptyDescription=""
  />
)
const button = () => screen.getByRole('button', { name: /已完成/ })
beforeEach(() => vi.mocked(request).mockReset())
afterEach(cleanup)

it('达到50项后才请求剩余页，响应不前进时保留原50项；重试同一位置可完成', async () => {
  const tail = Array.from({ length: 10 }, (_, i) => ({ id: 'z' + i, title: '剩余' + i, updatedAt: 1 }))
  vi.mocked(request)
    .mockResolvedValueOnce({ items: [], nextAfter: 't49' })
    .mockResolvedValueOnce({ items: tail, nextAfter: '' })
  render(view('a/b'))
  expect(request).not.toHaveBeenCalled()
  fireEvent.click(button())
  expect(await screen.findByRole('alert')).toHaveTextContent('任务列表未前进')
  expect(button()).toHaveTextContent('50/60')
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  expect(await screen.findByText('剩余9')).toBeVisible()
  expect(button()).toHaveTextContent('60/60')
  expect(vi.mocked(request).mock.calls.map(([url]) => url)).toEqual(
    Array(2).fill('/api/sessions/a%2Fb/spec-projection/tasks/done?after=t49')
  )
  fireEvent.click(button())
  fireEvent.click(button())
  expect(request).toHaveBeenCalledTimes(2)
})

it('离开分组会取消续页，并忽略迟到的旧会话结果；新会话独立读入', async () => {
  let settle!: (reply: unknown) => void
  vi.mocked(request).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        settle = resolve
      })
  )
  const v = render(view('old'))
  fireEvent.click(button())
  const signal = vi.mocked(request).mock.calls[0][1]!.signal!
  fireEvent.click(button())
  expect(signal.aborted).toBe(true)
  await act(async () => settle({ items: [{ id: 'wrong', title: '过期任务', updatedAt: 1 }], nextAfter: '' }))
  const own = page.map((t, i) => ({ ...t, id: 'new' + i }))
  vi.mocked(request).mockResolvedValueOnce({
    items: [{ id: 'fresh', title: '本地结果', updatedAt: 1 }],
    nextAfter: '',
  })
  v.rerender(view('new', own, 51))
  fireEvent.click(button())
  await waitFor(() => expect(button()).toHaveTextContent('51/51'))
  expect(screen.queryByText('过期任务')).toBeNull()
  expect(screen.getByText('本地结果')).toBeVisible()
  expect(vi.mocked(request).mock.calls[1][0]).toBe('/api/sessions/new/spec-projection/tasks/done?after=new49')
})
