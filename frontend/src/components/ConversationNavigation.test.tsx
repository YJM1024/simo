import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { Message, Session } from '../types'
import { MessageItem, Sidebar, TimelineGroups, type TimelineGroupMessage } from './library'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.useRealTimers()
})

it('移动鼠标预览最近的消息，快速扫过不会显示上一条摘要；触屏只响应点击', () => {
  vi.useFakeTimers()
  const messages: TimelineGroupMessage[] = ['parent', 'child'].map((id, index) => ({
    id, sessionId: id, sessionTitle: id, sessionOrder: index, isCurrentSession: index === 1,
    at: index + 1, role: 'agent', dateKey: '2026-12-12', summary: index ? '交付回执' : '上级委托',
  }))
  const jump = vi.fn()
  render(<TimelineGroups messages={messages} currentSessionId="child" activeMessageId="parent" onJump={jump} />)
  const rail = screen.getByRole('navigation', { name: '消息时间轴' })
  const [first, second] = within(rail).getAllByRole('button')
  vi.spyOn(first, 'getBoundingClientRect').mockReturnValue(new DOMRect(10, 10, 8, 8))
  vi.spyOn(second, 'getBoundingClientRect').mockReturnValue(new DOMRect(10, 70, 8, 8))
  function move(kind: 'mouse' | 'touch', y: number) {
    const event = new MouseEvent('pointermove', { bubbles: true, clientY: y })
    Object.defineProperty(event, 'pointerType', { value: kind })
    fireEvent(rail, event)
  }

  move('touch', 13)
  act(() => vi.advanceTimersByTime(150))
  expect(screen.queryByRole('tooltip')).toBeNull()
  move('mouse', 13)
  act(() => vi.advanceTimersByTime(80))
  move('mouse', 72)
  act(() => vi.advanceTimersByTime(119))
  expect(screen.queryByRole('tooltip')).toBeNull()
  act(() => vi.advanceTimersByTime(1))
  expect(screen.getByRole('tooltip')).toHaveTextContent('交付回执')
  expect(first).toHaveAttribute('aria-current', 'true')
  expect(jump).not.toHaveBeenCalled()
  fireEvent.mouseLeave(rail)
  act(() => vi.advanceTimersByTime(200))
  expect(screen.queryByRole('tooltip')).toBeNull()
  move('touch', 13)
  fireEvent.click(rail, { clientY: 13 })
  expect(jump).toHaveBeenCalledExactlyOnceWith('parent')
})

it('编辑会话名时单击和双击保留新文本，移出焦点后保存到原会话', async () => {
  const session: Session = { id: 'review', parentId: 'main', title: '待核对', createdAt: 1, pinned: false, archived: false }
  const save = vi.fn().mockResolvedValue(undefined)
  const select = vi.fn()
  render(<Sidebar sessions={[session]} activeId="main" onRename={save} onSelect={select}
    onCreate={vi.fn()} onRefresh={vi.fn()} connection="open" usageTotal={0} quotaPct={0}
    sessionCount={1} archivedCount={0} messageCount={0} statsError="" loading={false} error=""
    searchQuery="" onSearch={vi.fn()} searching={false} searchError="" onRetrySearch={vi.fn()}
    onArchive={vi.fn()} onPin={vi.fn()} />)
  fireEvent.doubleClick(screen.getByText('待核对'))
  const editor = screen.getByRole('textbox', { name: '重命名会话' })
  fireEvent.change(editor, { target: { value: ' 已复核 ' } })
  fireEvent.click(editor)
  fireEvent.doubleClick(editor)
  expect(editor).toHaveValue(' 已复核 ')
  expect(select).not.toHaveBeenCalled()
  fireEvent.blur(editor)
  await waitFor(() => expect(screen.queryByRole('textbox', { name: '重命名会话' })).toBeNull())
  expect(save).toHaveBeenCalledExactlyOnceWith('review', '已复核')
})

it('历史会话消息中的附件保留文件名，按附件标识下载并给旧记录提供可读名称', () => {
  const msg: Message = {
    id: 'receipt', sessionId: 'main', role: 'user', status: 'done', at: 1, text: '本次复核资料',
    attachments: [{ id: 'folder/一#', name: '核对表.csv' }, { id: 'older file' }],
  }
  render(<MessageItem message={msg} onCardAction={vi.fn()} />)
  const files = within(screen.getByRole('list', { name: '消息附件' }))
  const named = files.getByRole('link', { name: '核对表.csv' })
  expect(named).toHaveAttribute('href', '/api/uploads/' + encodeURIComponent('folder/一#'))
  expect(named).toHaveAttribute('download', '核对表.csv')
  expect(files.getByRole('link', { name: '附件' })).toHaveAttribute('href', '/api/uploads/older%20file')
})
