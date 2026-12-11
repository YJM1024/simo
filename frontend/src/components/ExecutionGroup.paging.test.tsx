import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { useLayoutEffect } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ExecutionGroup } from './library'
import { request } from '../api'
vi.mock('../api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../api')>()),
  request: vi.fn(),
}))

const page = Array.from({ length: 50 }, (_, i) => ({ id: 't' + i, title: '工作' + i, updatedAt: 0 }))
const view = (owner: string, rows = page, total = 60) => (
  <ExecutionGroup sessionId={owner} title="已完成" tone="done" defaultCount={3} tasks={rows} total={total} emptyTitle="暂无任务" emptyDescription="" />
)
const button = () => screen.getByRole('button', { name: /已完成/ })
beforeEach(() => vi.mocked(request).mockReset())
afterEach(cleanup)

it('默认显示3项，展开只显示50项并可显式前后翻页；失败重试不丢当前页', async () => {
  const tail = Array.from({ length: 10 }, (_, i) => ({ id: 'z' + i, title: '剩余' + i, updatedAt: 1 }))
  vi.mocked(request)
    .mockResolvedValueOnce({ items: [], nextAfter: 't49' })
    .mockResolvedValueOnce({ items: tail, nextAfter: '' })
  render(view('a/b'))
  expect(request).not.toHaveBeenCalled()
  expect(screen.getByText('工作2')).toBeVisible()
  expect(screen.queryByText('工作3')).toBeNull()
  fireEvent.click(button())
  expect(await screen.findByText('工作49')).toBeVisible()
  expect(screen.queryByText('剩余0')).toBeNull()
  expect(screen.getByRole('button', { name: '下一页' })).toBeEnabled()
  fireEvent.click(screen.getByRole('button', { name: '下一页' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('任务列表未前进')
  expect(button()).toHaveTextContent('50/60')
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  expect(await screen.findByText('剩余9')).toBeVisible()
  expect(button()).toHaveTextContent('10/60')
  expect(screen.queryByText('工作49')).toBeNull()
  expect(screen.getByRole('button', { name: '上一页' })).toBeEnabled()
  expect(screen.getByRole('button', { name: '下一页' })).toBeDisabled()
  fireEvent.click(screen.getByRole('button', { name: '上一页' }))
  expect(screen.getByText('工作49')).toBeVisible()
  expect(screen.queryByText('剩余9')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: '下一页' }))
  expect(screen.getByText('剩余9')).toBeVisible()
  expect(vi.mocked(request).mock.calls.map(([url]) => url)).toEqual(
    Array(2).fill('/api/sessions/a%2Fb/spec-projection/tasks/done?after=t49')
  )
})

it('切换会话会取消旧续页并丢弃迟到结果；新会话按自身游标继续', async () => {
  let settle!: (reply: unknown) => void
  vi.mocked(request).mockImplementationOnce(
    () => new Promise((resolve) => { settle = resolve })
  )
  const v = render(view('old'))
  fireEvent.click(button())
  fireEvent.click(screen.getByRole('button', { name: '下一页' }))
  const signal = vi.mocked(request).mock.calls[0][1]!.signal!
  const own = page.map((t, i) => ({ ...t, id: 'new' + i }))
  v.rerender(view('new', own, 51))
  vi.mocked(request).mockResolvedValueOnce({ items: [{ id: 'fresh', title: '本地结果', updatedAt: 1 }], nextAfter: '' })
  expect(signal.aborted).toBe(true)
  await act(async () => settle({ items: [{ id: 'wrong', title: '过期任务', updatedAt: 1 }], nextAfter: '' }))
  if (button().getAttribute('aria-expanded') !== 'true') fireEvent.click(button())
  expect(screen.getByText('工作49')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '下一页' }))
  await waitFor(() => expect(button()).toHaveTextContent('1/51'))
  expect(screen.queryByText('过期任务')).toBeNull()
  expect(screen.getByText('本地结果')).toBeVisible()
  expect(vi.mocked(request).mock.calls[1][0]).toBe('/api/sessions/new/spec-projection/tasks/done?after=new49')
})

it('50项刚显示时点击可用的下一页，切换首屏游标不会取消这个请求', async () => {
  let settle!: (reply: unknown) => void
  vi.mocked(request).mockImplementationOnce(() => new Promise((resolve) => { settle = resolve }))
  function ClickOnWideCommit({ rows }: { rows: typeof page }) {
    useLayoutEffect(() => {
      if (rows.length !== page.length) return
      const next = screen.getByRole<HTMLButtonElement>('button', { name: '下一页' })
      expect(next).toBeEnabled()
      next.click()
    }, [rows])
    return view('ready', rows)
  }
  const mounted = render(<ClickOnWideCommit rows={page.slice(0, 3)} />)
  fireEvent.click(button())
  expect(screen.getByRole('button', { name: '下一页' })).toBeDisabled()
  mounted.rerender(<ClickOnWideCommit rows={page} />)

  expect(vi.mocked(request).mock.calls.map(([url]) => url)).toEqual(['/api/sessions/ready/spec-projection/tasks/done?after=t49'])
  expect(vi.mocked(request).mock.calls[0][1]?.signal?.aborted).toBe(false)
  await act(async () => settle({ items: [{ id: 'next', title: '新一页工作', updatedAt: 1 }], nextAfter: '' }))
  expect(screen.getByText('新一页工作')).toBeVisible()
  expect(button()).toHaveTextContent('1/60')
})
