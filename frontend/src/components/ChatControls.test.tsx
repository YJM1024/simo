import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { Card, Message, Session } from '../types'
import { CardBlock, Composer, MessageItem, Sidebar } from './library'

const message: Message = { id: 'letter', sessionId: 'root', role: 'agent', text: '', at: 1000, status: 'done' }
const root: Session = { id: 'main', title: '主页', parentId: '', createdAt: 1, archived: false, pinned: false }
const work: Session = {
  ...root,
  id: 'work',
  parentId: 'main',
  title: '账目核查',
  messageCount: 4,
  hasUnread: true,
}
const archived: Session = { ...work, id: 'archived', title: '历年核查', archived: true }
afterEach(() => {
  cleanup()
  localStorage.clear()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

it('消息正文保留嵌套括号链接、代码内标记、段落、对齐列及转义竖线，错误的表头原样显示', () => {
  const text = [
    '**加粗** _斜体_ *强调*、~~作废~~、snake_case_identifier、' + '`**字面标记**`',
    '',
    '[凭证](https://example.org/evidence(2025))、[附件](local-file.example)、[无闭括号](https://example.org/x',
    '| 左 | 中 | 右 |',
    '| :-- | :--: | --: |',
    '| 甲\\|乙 | __值__ | 5 |',
    '| 短行 |',
    '',
    '| 旧表头 |',
    '| 不符合分隔行 |',
    '',
    '```text',
    '**不要加粗**',
    '```',
  ].join('\n')
  const view = render(<MessageItem message={{ ...message, text, category: 'delivery' }} onCardAction={vi.fn()} />)
  expect(screen.getByText('进度汇报')).toBeVisible()
  expect(screen.getByText('加粗').tagName).toBe('STRONG')
  expect(screen.getByText('斜体').tagName).toBe('EM')
  expect(screen.getByText('作废').tagName).toBe('DEL')
  expect(screen.getByText('**字面标记**').tagName).toBe('CODE')
  expect(screen.getByText('**不要加粗**').parentElement?.tagName).toBe('PRE')
  const link = screen.getByRole('link', { name: '凭证' })
  expect(link).toHaveAttribute('href', 'https://example.org/evidence(2025)')
  expect(link).toHaveAttribute('rel', 'noopener noreferrer')
  expect(screen.queryByRole('link', { name: '附件' })).toBeNull()
  const table = within(screen.getByRole('table'))
  expect(table.getAllByRole('row')).toHaveLength(3)
  expect(table.getByText('甲|乙')).toBeVisible()
  expect(table.getByRole('columnheader', { name: '中' })).toHaveStyle({ textAlign: 'center' })
  expect(table.getByRole('columnheader', { name: '右' })).toHaveStyle({ textAlign: 'right' })
  expect(view.container).toHaveTextContent('| 旧表头 | | 不符合分隔行 |')
})

it('回复失败支持两种历史状态与只读限制；进度消息关联原任务且复制保存整段原文', async () => {
  const retry = vi.fn(),
    open = vi.fn(),
    onCardAction = vi.fn()
  const view = render(
    <MessageItem message={{ ...message, status: 'error' }} onCardAction={onCardAction} onRetry={retry} />
  )
  expect(screen.getByText('回复生成失败，未返回内容。')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  expect(retry).toHaveBeenCalledWith(expect.objectContaining({ id: 'letter' }))
  view.rerender(
    <MessageItem message={{ ...message, status: 'failed' }} onCardAction={onCardAction} onRetry={retry} readOnly />
  )
  expect(screen.getByText('失败')).toBeVisible()
  expect(screen.queryByRole('button', { name: '重试' })).toBeNull()
  const text = '两行文本\n**准确原文**'
  const clipboard = vi.fn().mockResolvedValue(undefined)
  vi.stubGlobal('navigator', Object.create(navigator, { clipboard: { value: { writeText: clipboard } } }))
  view.rerender(
    <MessageItem
      message={{ ...message, text, category: 'progress', taskId: 'verify' }}
      taskInfo={{ onOpen: open }}
      onCardAction={onCardAction}
    />
  )
  fireEvent.click(screen.getByRole('button', { name: '查看任务' }))
  expect(open).toHaveBeenCalledOnce()
  fireEvent.click(screen.getByRole('button', { name: '复制消息' }))
  expect(await screen.findByText('已复制')).toBeVisible()
  expect(clipboard).toHaveBeenCalledWith(text)
})

it('剪贴板及旧接口均不可用时清理临时输入框、恢复原焦点并显示复制失败', async () => {
  const command = Object.getOwnPropertyDescriptor(document, 'execCommand')
  Object.defineProperty(document, 'execCommand', {
    configurable: true,
    value: () => {
      throw new Error('不可用')
    },
  })
  try {
    render(<MessageItem message={{ ...message, text: '待复制' }} onCardAction={vi.fn()} />)
    const copy = screen.getByRole('button', { name: '复制消息' })
    copy.focus()
    fireEvent.click(copy)
    expect(await screen.findByText('复制失败')).toBeVisible()
    expect(document.querySelector('textarea')).toBeNull()
    expect(copy).toHaveFocus()
  } finally {
    if (command) Object.defineProperty(document, 'execCommand', command)
    else Reflect.deleteProperty(document, 'execCommand')
  }
})

it('表单卡保存实际字段和动作，失败允许原样重试，复位和祖先只读作用于所有字段', async () => {
  const card: Card = {
    id: 'c',
    sessionId: 'root',
    messageId: 'letter',
    version: 3,
    status: 'active',
    schema: {
      title: '核对信息',
      blocks: [
        { type: 'text', id: 'help', props: { text: '选择月份' } },
        {
          type: 'form',
          id: 'form',
          props: {
            fields: [
              { kind: 'select', label: '月份', name: 'month', options: ['六月', '七月'] },
              { kind: 'textarea', label: '摘要', name: 'summary' },
              { kind: 'text', label: '名称', name: 'name' },
            ],
          },
          actions: [{ id: 'save', label: '保存' }],
        },
      ],
    },
  }
  const save = vi.fn().mockRejectedValueOnce(new Error('链接已断')).mockResolvedValueOnce(undefined)
  const view = render(<CardBlock card={card} onSubmit={save} />)
  fireEvent.change(screen.getByLabelText('月份'), { target: { value: '六月' } })
  fireEvent.change(screen.getByLabelText('名称'), { target: { value: '票款' } })
  fireEvent.change(screen.getByLabelText('摘要'), { target: { value: '三条' } })
  fireEvent.click(screen.getByRole('button', { name: '确认' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('链接已断')
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  await waitFor(() => expect(screen.getByRole('button', { name: '确认' })).toBeEnabled())
  expect(save.mock.calls).toEqual(Array(2).fill([card, 'save', { month: '六月', name: '票款', summary: '三条' }]))
  fireEvent.click(screen.getByRole('button', { name: '取消' }))
  expect(screen.getByLabelText('月份')).toHaveValue('')
  view.rerender(<CardBlock card={card} onSubmit={save} readOnly />)
  for (const item of ['月份', '名称', '摘要']) expect(screen.getByLabelText(item)).toBeDisabled()
  expect(screen.getByRole('button', { name: '确认' })).toBeDisabled()
})

it('组合输入确认键不发送，发送模式迁移/存储同步生效，流式回复中快捷键不能绕过发送按钮', async () => {
  localStorage.setItem('simo.composer.send-mode', 'enter-newline')
  const props = {
    onSend: vi.fn().mockResolvedValue(undefined),
    onStop: vi.fn(),
    streaming: false,
    disabled: false,
  }
  const view = render(<Composer {...props} />)
  expect(screen.getByText('Enter 换行，Shift+Enter 发送')).toBeVisible()
  expect(localStorage.getItem('simo.composer.sendMode')).toBe('shift-enter')
  expect(localStorage.getItem('simo.composer.send-mode')).toBeNull()
  const input = screen.getByRole('textbox')
  fireEvent.change(input, { target: { value: '正在审阅' } })
  fireEvent.keyDown(input, { key: 'Enter' })
  fireEvent.compositionStart(input)
  fireEvent.keyDown(input, { key: 'Enter', shiftKey: true })
  fireEvent.compositionEnd(input)
  fireEvent.keyDown(input, { key: 'Enter', shiftKey: true })
  expect(props.onSend).not.toHaveBeenCalled()
  view.rerender(<Composer {...props} streaming />)
  const future = Date.now() + 100
  vi.spyOn(Date, 'now').mockReturnValue(future)
  fireEvent.keyDown(input, { key: 'Enter', ctrlKey: true })
  expect(props.onSend).not.toHaveBeenCalled()
  expect(screen.getByRole('button', { name: '发送' })).toBeDisabled()
  fireEvent.click(screen.getByRole('button', { name: '停止' }))
  expect(props.onStop).toHaveBeenCalledOnce()
  view.rerender(<Composer {...props} />)
  act(() =>
    window.dispatchEvent(new StorageEvent('storage', { key: 'simo.composer.sendMode', newValue: 'enter' }))
  )
  expect(screen.getByText('Enter 发送，Shift+Enter 换行')).toBeVisible()
  fireEvent.keyDown(input, { key: 'Enter' })
  await waitFor(() => expect(props.onSend).toHaveBeenCalledWith('正在审阅'))
  fireEvent.click(screen.getByRole('button', { name: /切换发送方式/ }))
  expect(localStorage.getItem('simo.composer.sendMode')).toBe('shift-enter')
})

it('归档禁发，重试预填时恢复光标和原文，提交失败可直接重试', async () => {
  const send = vi.fn().mockRejectedValueOnce(new Error('连接失败')).mockResolvedValueOnce(undefined)
  const props = { onSend: send, onStop: vi.fn(), streaming: false }
  const view = render(<Composer {...props} disabled prefill={{ text: ' 重试原文 ', seq: 1 }} />)
  expect(screen.getByRole('textbox')).toBeDisabled()
  expect(screen.getByRole('button', { name: '发送' })).toBeDisabled()
  view.rerender(<Composer {...props} disabled={false} prefill={{ text: ' 重试原文 ', seq: 2 }} />)
  const input = screen.getByRole('textbox') as HTMLTextAreaElement
  expect(input).toHaveFocus()
  expect(input.selectionStart).toBe(input.value.length)
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('连接失败')
  expect(input).toHaveValue('重试原文')
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  expect(input).toHaveValue('')
})

it('会话树按命中和归档状态显示嵌套行，菜单键盘与重命名保留当前选中会话', async () => {
  const props = {
    sessions: [{ ...root, children: [work, archived] }],
    activeId: 'main',
    onSelect: vi.fn(),
    onRename: vi.fn().mockRejectedValueOnce(new Error('重命名失败')).mockResolvedValueOnce(undefined),
    onCreate: vi.fn(),
    onRefresh: vi.fn(),
    connection: 'open',
    usageTotal: 3200,
    quotaPct: 3,
    sessionCount: 3,
    archivedCount: 1,
    messageCount: 4,
    statsError: '',
    loading: false,
    error: '',
    searchQuery: '',
    onSearch: vi.fn(),
    searching: false,
    searchError: '',
    onRetrySearch: vi.fn(),
    onArchive: vi.fn(),
    onPin: vi.fn(),
  }
  const view = render(<Sidebar {...props} />)
  const row = () => screen.getByText('账目核查').closest('[data-session-id]')!
  expect(screen.getByLabelText('未读')).toBeVisible()
  expect(screen.queryByText('历年核查')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: '折叠 子会话: 主页' }))
  expect(screen.queryByText('账目核查')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: '展开 子会话: 主页' }))
  const menu = within(row() as HTMLElement).getByRole('button', { name: '会话操作' })
  fireEvent.keyDown(menu, { key: 'Enter' })
  expect(props.onSelect).not.toHaveBeenCalled()
  fireEvent.click(menu)
  fireEvent.click(screen.getByRole('button', { name: '置顶' }))
  expect(props.onPin).toHaveBeenCalledWith('work', true)
  fireEvent.keyDown(row(), { key: ' ' })
  expect(props.onSelect).toHaveBeenCalledWith('work')
  const selects = props.onSelect.mock.calls.length
  fireEvent.doubleClick(row())
  const input = screen.getByRole('textbox', { name: '重命名会话' })
  fireEvent.change(input, { target: { value: ' 新标题 ' } })
  fireEvent.keyDown(input, { key: 'Enter' })
  await waitFor(() => expect(props.onRename).toHaveBeenCalledWith('work', '新标题'))
  expect(props.onSelect).toHaveBeenCalledTimes(selects)
  expect(input).toHaveValue(' 新标题 ')
  fireEvent.keyDown(input, { key: 'Enter' })
  await waitFor(() => expect(screen.queryByRole('textbox', { name: '重命名会话' })).toBeNull())
  fireEvent.doubleClick(row())
  const editing = screen.getByRole('textbox', { name: '重命名会话' })
  fireEvent.change(editing, { target: { value: '不提交的标题' } })
  fireEvent.keyDown(editing, { key: 'Escape' })
  expect(screen.queryByRole('textbox', { name: '重命名会话' })).toBeNull()
  expect(props.onRename).toHaveBeenCalledTimes(2)
  expect(within(row() as HTMLElement).getByText('账目核查')).toBeVisible()
  view.rerender(<Sidebar {...props} searchQuery="不存在" />)
  expect(screen.getByText('没有匹配的会话')).toBeVisible()
  view.rerender(<Sidebar {...props} searchQuery="核查" searchError="暂时无法查找" />)
  fireEvent.click(within(screen.getByRole('alert')).getByRole('button', { name: '重试' }))
  expect(props.onRetrySearch).toHaveBeenCalledOnce()
  view.rerender(<Sidebar {...props} activeId="work" messageCount={209} />)
  expect(row()).toHaveAttribute('aria-current', 'page')
  expect(row().querySelector('.session-count')).toHaveTextContent('4')
  expect(screen.getByText('3 个会话 · 归档 1 · 209 条消息')).toBeVisible()
  view.rerender(<Sidebar {...props} activeId="main" messageCount={209} />)
  expect(row()).not.toHaveAttribute('aria-current')
  expect(row().querySelector('.session-count')).toHaveTextContent('4')
  expect(screen.getByText('3 个会话 · 归档 1 · 209 条消息')).toBeVisible()
  view.rerender(<Sidebar {...props} sessions={[]} messageCount={null} usageTotal={null} statsError="统计不可读" loading />)
  expect(screen.getByText('会话加载中…')).toBeVisible()
  expect(screen.getByLabelText('当前可见 0 个会话')).toHaveTextContent('—')
  expect(screen.getByText('统计加载失败')).toBeVisible()
  expect(screen.queryByText(/0 条消息/)).toBeNull()
  view.rerender(<Sidebar {...props} sessions={[]} error="树不可读" />)
  expect(screen.getByRole('alert')).toHaveTextContent('树不可读')
  expect(screen.queryByText('暂无会话')).toBeNull()
  view.rerender(<Sidebar {...props} sessions={[]} />)
  expect(screen.getByText('暂无会话')).toBeVisible()
  expect(screen.queryByRole('alert')).toBeNull()

  props.onRename.mockClear()
  view.rerender(<Sidebar {...props} sessions={[work, root]} activeId="work" />)
  fireEvent.doubleClick(screen.getByText('账目核查'))
  const optimisticInput = screen.getByRole<HTMLInputElement>('textbox', { name: '重命名会话' })
  expect(optimisticInput).toHaveFocus()
  fireEvent.change(optimisticInput, { target: { value: '同步时重命名' } })
  optimisticInput.setSelectionRange(1, 3, 'backward')
  view.rerender(<Sidebar {...props} sessions={[{ ...root, children: [work] }]} activeId="work" />)
  const syncedInput = screen.getByRole<HTMLInputElement>('textbox', { name: '重命名会话' })
  expect(optimisticInput).not.toBeInTheDocument()
  expect(syncedInput.closest('.session-row')).toHaveAttribute('data-depth', '1')
  expect(syncedInput).toHaveValue('同步时重命名')
  expect(syncedInput).toHaveFocus()
  expect([syncedInput.selectionStart, syncedInput.selectionEnd, syncedInput.selectionDirection]).toEqual([1, 3, 'backward'])
  fireEvent.keyDown(document.activeElement!, { key: 'Enter' })
  await waitFor(() => expect(screen.queryByRole('textbox', { name: '重命名会话' })).toBeNull())
  expect(props.onRename).toHaveBeenCalledExactlyOnceWith('work', '同步时重命名')
})
