import { act, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { memoryFixture } from '../../testing/memory-fixture'
import { ConsolidationView } from './MemoryOperations'

afterEach(() => vi.unstubAllGlobals())

it('巩固处理中只提交一次，失败后保留原列表并允许同会话重试', async () => {
  const api = memoryFixture()
  let failFirst!: (response: Response) => void
  const firstResult = new Promise<Response>(resolve => { failFirst = resolve })
  let postCount = 0
  const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
    if (init?.method === 'POST' && ++postCount === 1) return firstResult
    const response = api.route(url, init?.method, String(init?.body ?? ''))
    return Response.json(response.body, { status: response.code })
  })
  vi.stubGlobal('fetch', fetchMock)
  render(<ConsolidationView sessionId="project/01" />)

  const action = await screen.findByRole('button', { name: '巩固本会话' })
  const reads = () => api.calls.filter(call => call.method === 'GET')
  expect(reads().map(call => call.path)).toEqual(['/api/memory/consolidation?sessionId=project%2F01'])
  act(() => {
    fireEvent.click(action)
    fireEvent.click(action)
  })
  expect(screen.getByRole('button', { name: '处理中…' })).toBeDisabled()
  expect(postCount).toBe(1)
  expect(screen.getByText('本会话暂无巩固记录。')).toBeVisible()

  await act(async () => { failFirst(Response.json({ code: 'internal' }, { status: 503 })) })
  expect(screen.getByRole('alert')).toHaveTextContent('503')
  expect(reads()).toHaveLength(1)
  expect(screen.getByText('本会话暂无巩固记录。')).toBeVisible()
  expect(screen.getByRole('button', { name: '巩固本会话' })).toBeEnabled()
  fireEvent.click(screen.getByRole('button', { name: '巩固本会话' }))

  expect(await screen.findByText('已处理 3 条记录')).toBeVisible()
  expect(screen.getByRole('status')).toHaveTextContent('巩固处理结果 · 已完成')
  expect(screen.queryByRole('alert')).toBeNull()
  expect(reads().map(call => call.path)).toEqual([
    '/api/memory/consolidation?sessionId=project%2F01',
    '/api/memory/consolidation?sessionId=project%2F01',
  ])
  expect(fetchMock.mock.calls.filter(([, init]) => init?.method === 'POST')
    .map(([url, init]) => [url, JSON.parse(String(init?.body))])).toEqual([
    ['/api/maintenance/memory/consolidate', { sessionId: 'project/01' }],
    ['/api/maintenance/memory/consolidate', { sessionId: 'project/01' }],
  ])
})
