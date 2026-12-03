import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ApiError, request } from '../api'
import { MemoryEntry } from './MemoryEntry'
import { errorMessage, memoryPath } from './MemoryRead'

vi.mock('../api', async importOriginal => ({
  ...(await importOriginal<typeof import('../api')>()),
  request: vi.fn(),
}))

const api = vi.mocked(request)
const scopes = { scopes: [{ scope: 'global', count: 1 }, { scope: 'conversation', count: 2 }] }
const item = { id: 'm-1', content: 'Use the sealed workspace', scope: 'global', source: 'user', authority: 'user_confirmed', updatedAt: 1800000000000, version: 3 }
const showModalDescriptor = Object.getOwnPropertyDescriptor(HTMLDialogElement.prototype, 'showModal')
const closeDescriptor = Object.getOwnPropertyDescriptor(HTMLDialogElement.prototype, 'close')

beforeEach(() => {
  localStorage.clear()
  Object.defineProperty(HTMLDialogElement.prototype, 'showModal', { configurable: true, value(this: HTMLDialogElement) { this.open = true } })
  Object.defineProperty(HTMLDialogElement.prototype, 'close', { configurable: true, value(this: HTMLDialogElement) { this.open = false; this.dispatchEvent(new Event('close')) } })
  api.mockReset().mockImplementation(async (path: string, init?: RequestInit) => {
    if (path === '/api/memory/scopes') return scopes
    if (path.startsWith('/api/memory/items')) return { items: [item] }
    if (path === '/api/memory/conflicts') return { conflicts: [{ id: 'c1', scope: 'project', items: [item, { ...item, id: 'm-2', content: 'Use the temporary workspace' }], reason: 'Contradictory workspace policy', status: 'disputed' }] }
    if (path === '/api/memory/entities') return { entities: [{ id: 'e1', kind: 'project', name: 'SIMO' }] }
    if (path === '/api/memory/graph?entityId=e1') return { edges: [{ from: 'e1', to: 'e2', relType: 'depends_on' }] }
    if (path.startsWith('/api/memory/pyramid')) return { nodes: [{ id: 'p1', entityId: 'e1', text: 'Use the sealed workspace' }] }
    if (path.startsWith('/api/memory/recall?')) return { mode: 'R2', vectorEnabled: true, items: [{ itemId: 'm-1', content: item.content, cite: 'm-1', why: 'semantic match', score: 0.87654 }], paths: [{ entities: ['SIMO', 'workspace'], cite: ['m-1'] }], warnings: ['ambiguous'], trace: { paths: [{ name: 'vector', ranks: 4 }] } }
    if (path.startsWith('/api/memory/consolidation')) return { jobs: [{ id: 'j1', status: 'done', createdCount: 1, mergedCount: 2, conflictCount: 1 }], enabled: true, threshold: 20 }
    if (path === '/api/memory/maintenance') return { schemaVersion: 2, readModel: 'sqlite', legacyItems: 3, items: 10, missingItems: 1, unmigratedItems: 2, indexedItems: 9, lastRebuiltAt: 1800000000000, vectorEnabled: false, vectorDocuments: 0 }
    if (init?.method === 'POST' && String(path).includes('/api/maintenance/memory/')) return { job: { id: 'j2', status: 'done', createdCount: 1, mergedCount: 0, conflictCount: 0 }, entities: 4, edges: 7, vectors: { documents: 6 } }
    throw new Error(`unexpected memory request: ${init?.method ?? 'GET'} ${path}`)
  })
})

afterEach(() => {
  cleanup()
  if (showModalDescriptor) Object.defineProperty(HTMLDialogElement.prototype, 'showModal', showModalDescriptor)
  else delete (HTMLDialogElement.prototype as Partial<HTMLDialogElement>).showModal
  if (closeDescriptor) Object.defineProperty(HTMLDialogElement.prototype, 'close', closeDescriptor)
  else delete (HTMLDialogElement.prototype as Partial<HTMLDialogElement>).close
  vi.restoreAllMocks()
})

it('opens the memory panel and reads scoped entries, graph, pyramid, conflicts, recall and maintenance', async () => {
  render(<MemoryEntry sessionId="main" />)
  fireEvent.click(screen.getByRole('button', { name: '记忆' }))
  expect(await screen.findByText('Use the sealed workspace')).toBeVisible()
  expect(document.querySelector('.memory-meta')?.textContent).toContain('用户确认')

  fireEvent.click(screen.getByRole('button', { name: '实体与关系' }))
  expect(await screen.findByText((_content, element) => element?.tagName === 'LI' && element.textContent?.includes('依赖') === true)).toBeVisible()
  expect(await screen.findByText('Use the sealed workspace')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '争议' }))
  expect(await screen.findByText('Contradictory workspace policy')).toBeVisible()
  expect(screen.getByText('Use the temporary workspace')).toBeVisible()

  fireEvent.click(screen.getByRole('button', { name: '召回' }))
  fireEvent.change(screen.getByLabelText('召回问题'), { target: { value: 'workspace policy' } })
  fireEvent.click(screen.getByRole('button', { name: '查询召回' }))
  await screen.findByText(/召回模式/)
  expect(document.querySelector('.memory-rank .memory-meta span:last-child')?.textContent).toContain('0.8765')
  expect(screen.getByText(/本次向量候选 4 条/)).toBeVisible()
  expect(screen.getByText(/存在多个可能匹配项/)).toBeVisible()

  fireEvent.click(screen.getByRole('button', { name: '向量与巩固' }))
  fireEvent.click(await screen.findByRole('button', { name: '巩固本会话' }))
  expect(await screen.findByRole('status')).toHaveTextContent('巩固处理结果 · 已完成')
  expect(api).toHaveBeenCalledWith('/api/maintenance/memory/consolidate', expect.objectContaining({ method: 'POST', body: '{"sessionId":"main"}' }))

  fireEvent.click(screen.getByRole('button', { name: '迁移与索引' }))
  expect(await screen.findByText('当前条目')).toBeVisible()
  expect(screen.getByText('10', { selector: 'dd' })).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '重建记忆索引' }))
  expect(await screen.findByRole('status')).toHaveTextContent('已重建索引 · 4 个实体 · 7 条关系 · 6 条向量')
})

it('shows permission errors and retries without retaining the previous scope result', async () => {
  let fail = true
  api.mockImplementation(async (path: string) => {
    if (path === '/api/memory/scopes' && fail) throw new ApiError('forbidden', 403)
    if (path === '/api/memory/scopes') return scopes
    if (path.startsWith('/api/memory/items')) return { items: [] }
    throw new Error(`unexpected memory request: ${path}`)
  })
  render(<MemoryEntry sessionId="main" />)
  fireEvent.click(screen.getByRole('button', { name: '记忆' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('没有权限访问这项记忆数据。')
  fail = false
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  expect(await screen.findByText('暂无记忆条目。可在对话中告诉司墨要记住的内容。')).toBeVisible()
  expect(errorMessage('unknown')).toBe('读取记忆失败')
  expect(errorMessage(new Error('offline'))).toBe('offline')
  expect(memoryPath('items', { scope: 'a b', q: '' })).toBe('/api/memory/items?scope=a+b')
})

it('resets prior results when the memory dialog closes and reopens for another scope', async () => {
  const { rerender } = render(<MemoryEntry sessionId="main" />)
  fireEvent.click(screen.getByRole('button', { name: '记忆' }))
  expect(await screen.findByText('Use the sealed workspace')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '关闭记忆' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  rerender(<MemoryEntry sessionId="review" />)
  fireEvent.click(screen.getByRole('button', { name: '记忆' }))
  expect(await screen.findByText('Use the sealed workspace')).toBeVisible()
  expect(api).toHaveBeenCalledWith('/api/memory/items', expect.anything())
})
