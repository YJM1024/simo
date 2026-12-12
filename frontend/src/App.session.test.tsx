import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import App, { ACTIVE_SESSION_KEY } from './app'
import * as api from './api'
import * as tabsync from './tabsync'
import type { Message, Session, TaskDetailPayload, TaskPlan, TaskView } from './types'
import type { ComponentProps } from 'react'
import type { Composer, ConversationPanel, Sidebar, MessageItem, RightPanel } from './components'

const views = vi.hoisted(() => ({
  inspector: null as ComponentProps<typeof RightPanel> | null,
  sidebar: null as ComponentProps<typeof Sidebar> | null,
  sync: null as Parameters<typeof tabsync.useTabSync>[0] | null,
  messages: new Map<string, ComponentProps<typeof MessageItem>>(),
}))

// Isolate the App controller. Its child views only record values or dispatch a user intent.
vi.mock('./components', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./components')>()
  return {
    ...actual,
    Sidebar: (props: ComponentProps<typeof Sidebar>) => {
      views.sidebar = props
      return (
        <aside>
          <span data-testid="stats">
            {props.sessionCount}/{props.archivedCount}/{props.messageCount}
          </span>
          <button onClick={() => props.onSelect('main')}>选择主会话</button>
          <button onClick={() => props.onSelect('child')}>选择子会话</button>
          <button onClick={props.onRefresh}>更新树</button>
          <button onClick={props.onCreate}>添加草稿</button>
        </aside>
      )
    },
    Composer: (props: ComponentProps<typeof Composer>) => (
      <div>
        <span data-testid="selected">{props.session?.id}</span>
        <button onClick={() => void props.onSend('报销凭证').catch(() => {})}>提交正文</button>
        <button onClick={props.onStop}>停止回复</button>
      </div>
    ),
    ConversationPanel: (props: ComponentProps<typeof ConversationPanel>) => <div>{props.children}</div>,
    MessageItem: (props: ComponentProps<typeof MessageItem>) => {
      views.messages.set(props.message.id, props)
      return (
        <div data-testid={props.message.id}>
          {props.message.text}|{props.message.status}
        </div>
      )
    },
    RightPanel: (props: ComponentProps<typeof RightPanel>) => {
      views.inspector = props
      return null
    },
    TimelineGroups: () => null,
  }
})
vi.mock('./tabsync', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./tabsync')>()
  return {
    ...actual,
    tabId: 'local',
    publishTabSync: vi.fn(),
    useTabSync: (handler: Parameters<typeof tabsync.useTabSync>[0]) => {
      views.sync = handler
    },
  }
})
vi.mock('./memory/MemoryEntry', () => ({ MemoryEntry: () => null }))
vi.mock('./api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./api')>()
  return {
    ...actual,
    ...Object.fromEntries(
      [
        'listSessions',
        'listMessages',
        'getStats',
        'getSpecProjection',
        'getPermissions',
        'listSessionTasks',
        'getSessionDeliverables',
        'markSessionRead',
        'sendChat',
        'connectEvents',
        'createSessionDraft',
        'getTaskDetail',
        'getTaskGraph',
        'resumeTask',
        'decideTaskConfirmation',
        'changeTaskState',
        'confirmTaskPlan',
        'rejectTaskPlan',
        'getArtifactContent',
        'getAllSessionMessages',
        'pinSession',
        'unpinSession',
        'renameSession',
        'archiveSession',
        'unarchiveSession',
        'submitCardAction',
      ].map((key) => [key, vi.fn()])
    ),
  }
})

const child: Session = {
  id: 'child',
  parentId: 'main',
  title: '工作',
  createdAt: 2,
  pinned: false,
  archived: false,
  hasUnread: true,
}
const root: Session = {
  ...child,
  id: 'main',
  parentId: '',
  title: '主会话',
  archived: 0,
  hasUnread: false,
  children: [child],
}
const item = (id: string, sessionId: string, text: string, status = 'done'): Message => ({
  id,
  sessionId,
  text,
  status,
  at: 1,
  role: 'agent',
})
let tree: Session[]
let messages: Record<string, Message[]>
const stop = vi.fn()
beforeEach(() => {
  vi.resetAllMocks()
  views.messages.clear()
  views.inspector = null
  localStorage.clear()
  tree = [{ ...root, children: [{ ...child }] }]
  messages = { main: [item('intro', 'main', '主页内容')], child: [item('work', 'child', '工作内容')] }
  vi.mocked(api.listSessions).mockImplementation(async () => ({ tree, notModified: false }))
  vi.mocked(api.listMessages).mockImplementation(async (id) => ({ messages: messages[id] ?? [] }))
  vi.mocked(api.getStats).mockResolvedValue({
    buckets: [{ label: '今天', start: 1, tokens: 12, messages: 3, tasks: 1 }],
    totals: { tokens: 0, messages: 0, tasks: 0 },
  })
  vi.mocked(api.getSpecProjection).mockResolvedValue({ notModified: false, projection: null })
  vi.mocked(api.getPermissions).mockResolvedValue({})
  vi.mocked(api.markSessionRead).mockResolvedValue(undefined)
  vi.mocked(api.listSessionTasks).mockResolvedValue({
    tasks: [],
    counts: { all: 0, pending: 0, running: 0, failed: 0, done: 0 },
    total: 0,
    hasMore: false,
  })
  vi.mocked(api.getSessionDeliverables).mockResolvedValue({ groups: [], total: 0, fileCount: 0, hasMore: false })
  vi.mocked(api.connectEvents).mockReturnValue({ stop, close: vi.fn() })
})
afterEach(cleanup)

it.each([true, 1])('恢复旧选中项时兼容归档字段 %s，回落主会话并只统计一次重复出现的子会话', async (archived) => {
  localStorage.setItem(ACTIVE_SESSION_KEY, 'child')
  tree = [
    {
      ...root,
      children: [
        { ...child, archived },
        { ...child, archived },
      ],
    },
  ]
  render(<App />)
  await waitFor(() => expect(screen.getByTestId('selected')).toHaveTextContent('main'))
  expect(await screen.findByTestId('intro')).toHaveTextContent('主页内容')
  expect(screen.getByTestId('stats')).toHaveTextContent('2/1/3')
  expect(localStorage.getItem(ACTIVE_SESSION_KEY)).toBe('main')
  expect(screen.queryByTestId('work')).toBeNull()
})

it('切换所有者时标记该会话已读；304 不清除工作区与数字', async () => {
  render(<App />)
  await screen.findByTestId('intro')
  fireEvent.click(screen.getByText('选择子会话'))
  expect(await screen.findByTestId('work')).toHaveTextContent('工作内容')
  await waitFor(() => expect(api.markSessionRead).toHaveBeenCalledWith('child'))
  vi.mocked(api.listSessions).mockResolvedValueOnce({ notModified: true })
  fireEvent.click(screen.getByText('更新树'))
  expect(screen.getByTestId('selected')).toHaveTextContent('child')
  expect(screen.getByTestId('stats')).toHaveTextContent('2/0/3')
})

it('发送方为失败重发复用幂等键，成功后再发同文生成新键', async () => {
  vi.mocked(api.sendChat).mockRejectedValueOnce(new Error('网络中断')).mockResolvedValue({})
  render(<App />)
  await screen.findByTestId('intro')
  const send = screen.getByText('提交正文')
  fireEvent.click(send)
  await screen.findByText('网络中断')
  fireEvent.click(send)
  await waitFor(() => expect(api.sendChat).toHaveBeenCalledTimes(2))
  await waitFor(() => expect(screen.queryByText('网络中断')).toBeNull())
  fireEvent.click(send)
  await waitFor(() => expect(api.sendChat).toHaveBeenCalledTimes(3))
  const keys = vi.mocked(api.sendChat).mock.calls.map(([session, text, key]) => {
    expect([session, text]).toEqual(['main', '报销凭证'])
    return key
  })
  expect(keys[0]).toBeTruthy()
  expect(keys[1]).toBe(keys[0])
  expect(keys[2]).not.toBe(keys[1])
})

it('停止并发中回复逐个按消息 ID 发送，并保留已经完成的消息', async () => {
  messages.main = [
    item('a', 'main', '第一条', 'streaming'),
    item('b', 'main', '第二条', 'streaming'),
    item('c', 'main', '已有回复'),
  ]
  render(<App />)
  await screen.findByTestId('b')
  fireEvent.click(screen.getByText('停止回复'))
  expect(stop.mock.calls).toEqual([['a'], ['b']])
  expect(screen.getByTestId('a')).toHaveTextContent('stopped')
  expect(screen.getByTestId('b')).toHaveTextContent('stopped')
  expect(screen.getByTestId('c')).toHaveTextContent('done')
})

const task: TaskView = {
  id: 'task',
  sessionId: 'main',
  title: '核账事项',
  mode: 'plan',
  status: 'blocked',
  displayStatus: 'pending',
  waitingReason: 'resource',
  createdAt: 1,
  updatedAt: 2,
}
const detail: TaskDetailPayload = {
  task,
  steps: [{ id: 's', seq: 2, status: 'running', title: '核对明细', traceCount: 1 }],
  traces: [],
  deliverables: [],
  tracesHasMore: false,
}
const inspector = () => {
  if (!views.inspector) throw new Error('未挂载任务面板')
  return views.inspector
}
const info = (messageId: string) => {
  const info = views.messages.get(messageId)?.taskInfo
  if (!info) throw new Error('未找到任务消息 ' + messageId)
  return info
}

it('恢复任务可从返回的步骤快照定位；可重试详情、切图、正确关闭并保留所选会话', async () => {
  vi.mocked(api.listSessionTasks).mockResolvedValue({
    tasks: [task],
    counts: { all: 1, running: 0, pending: 1, done: 0, failed: 0 },
    total: 1,
    hasMore: false,
  })
  vi.mocked(api.getTaskDetail).mockRejectedValueOnce(new Error('详情暂时不可用')).mockResolvedValue(detail)
  vi.mocked(api.resumeTask).mockResolvedValue({ resumedStepId: 's' })
  vi.mocked(api.getTaskGraph)
    .mockRejectedValueOnce(new Error('依赖图离线'))
    .mockResolvedValue({ nodes: [task], edges: [], layers: [{ index: 0, nodeIds: ['task'] }], total: 1 })
  render(<App />)
  await screen.findByTestId('intro')
  await act(async () => inspector().onOpenTask?.(task))
  await waitFor(() => expect(inspector().detailError).toContain('暂时不可用'))
  await act(async () => inspector().onRetryDetail?.())
  await waitFor(() => expect(inspector().detail?.steps[0].title).toBe('核对明细'))
  await act(async () => inspector().onResumeDetail?.())
  await waitFor(() => expect(inspector().resumeNotice).toBe('已从第 2 步「核对明细」继续'))
  expect(api.resumeTask).toHaveBeenCalledWith('main', 'task', '用户从任务卡恢复')
  await act(async () => inspector().onCloseDetail?.())
  expect(inspector().detail).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: '任务图' }))
  await waitFor(() => expect(inspector().graphError).toBe('依赖图离线'))
  await act(async () => inspector().onRetryGraph?.())
  expect(inspector().graph?.nodes[0].id).toBe('task')
  await act(async () => inspector().onCloseGraph?.())
  expect(inspector().graphOpen).toBe(false)
})

it('消息方案在失败和拒绝后不伪造已创建任务，确认报告的关联子会话才触发树更新', async () => {
  const plan: TaskPlan = {
    id: 'p',
    sessionId: 'main',
    complexity: 'C3',
    status: 'pending',
    planSteps: [],
    taskIds: [],
    childSessionIds: [],
    createdAt: 1,
    taskCount: 1,
    childSessionCount: 1,
    attempt: 1,
  }
  messages.main.push({ ...item('plan', 'main', '方案'), category: 'confirmation', taskPlan: plan })
  vi.mocked(api.rejectTaskPlan)
    .mockRejectedValueOnce(new Error('方案暂未保存'))
    .mockResolvedValue({ plan: { ...plan, status: 'rejected' } })
  vi.mocked(api.confirmTaskPlan).mockResolvedValue({
    plan: { ...plan, status: 'confirmed', taskIds: ['new'], childSessionIds: ['fork'] },
  })
  render(<App />)
  await screen.findByTestId('plan')
  await act(async () => info('plan').onRejectPlan?.())
  await waitFor(() => expect(info('plan').error).toBe('方案暂未保存'))
  expect(views.messages.get('plan')?.message.taskPlan?.taskIds).toEqual([])
  const before = vi.mocked(api.listSessions).mock.calls.length
  await act(async () => info('plan').onRejectPlan?.())
  expect(api.rejectTaskPlan).toHaveBeenCalledWith('main', 'p', '用户拒绝方案')
  expect(api.listSessions).toHaveBeenCalledTimes(before)
  await act(async () => info('plan').onConfirmPlan?.())
  expect(api.confirmTaskPlan).toHaveBeenCalledWith('main', 'p')
  expect(vi.mocked(api.listSessions).mock.calls.length).toBeGreaterThan(before)
})

it('交付物追加合并已有任务组与新任务，失败保留错误可重试；同名文件按 ID 分辨', async () => {
  const file = (id: string) => ({
    id,
    name: '报表.txt',
    size: 8,
    createdAt: 1,
    mime: 'text/plain',
    downloadUrl: '/files/' + id,
  })
  const group = (id: string, ids: string[]) => ({
    taskId: id,
    taskTitle: id,
    taskStatus: 'done',
    files: ids.map(file),
  })
  const first = { groups: [group('A', ['f1'])], fileCount: 1, total: 1, hasMore: true }
  vi.mocked(api.getSessionDeliverables)
    .mockResolvedValueOnce(first)
    .mockRejectedValueOnce(new Error('暂时离线'))
    .mockResolvedValueOnce({
      ...first,
      groups: [group('A', ['f1', 'f2']), group('B', ['f3'])],
      fileCount: 3,
      total: 2,
      hasMore: false,
    })
  const open = vi.spyOn(window, 'open').mockReturnValue(null)
  try {
    render(<App />)
    await screen.findByTestId('intro')
    await waitFor(() => expect(inspector().deliverablesFileCount).toBe(1))
    await act(async () => inspector().onLoadMoreDeliverables?.())
    expect(inspector().deliverablesError).toBe('暂时离线')
    expect(inspector().deliverableGroups?.[0].files).toHaveLength(1)
    await act(async () => inspector().onLoadMoreDeliverables?.())
    expect(inspector().deliverableGroups?.map((g) => [g.taskId, g.files.map((f) => f.id)])).toEqual([
      ['A', ['f1', 'f2']],
      ['B', ['f3']],
    ])
    expect(inspector().deliverablesFileCount).toBe(3)
    inspector().onOpenFile?.(file('f3'))
    expect(open).toHaveBeenCalledWith('/files/f3', '_blank', 'noopener')
  } finally {
    open.mockRestore()
  }
})

it('WebSocket 的游标只取最大值，过期回复被丢弃，重连后从已选会话范围重新取数', async () => {
  render(<App />)
  await screen.findByTestId('intro')
  const live = vi.mocked(api.connectEvents).mock.calls.at(-1)![1]
  await act(async () => {
    live.onCursor?.(99)
    live.onCursor?.(95)
  })
  expect(live.since?.()).toBe(99)
  await act(async () => {
    live.onDelta({ id: 'good', sessionId: 'main', delta: '新片段', seq: 2 })
    live.onDelta({ id: 'good', sessionId: 'main', delta: '重复', seq: 2 })
    live.onDelta({ id: 'bad', sessionId: 'child', delta: '其余会话', seq: 1 })
  })
  expect(screen.getByTestId('good')).toHaveTextContent('新片段')
  expect(screen.getByTestId('good')).not.toHaveTextContent('重复')
  expect(screen.queryByTestId('bad')).toBeNull()
  const previous = vi.mocked(api.listMessages).mock.calls.length
  await act(async () => {
    live.onStatus('reconnecting')
    live.onStatus('open')
  })
  await waitFor(() => expect(vi.mocked(api.listMessages).mock.calls.length).toBeGreaterThan(previous))
  expect(api.listMessages).toHaveBeenLastCalledWith('main')
})

it('远端选择和祖先链更新作用于本地阅读范围，过期、重放或本标签帧均不回写广播', async () => {
  vi.mocked(api.getAllSessionMessages).mockResolvedValue({ messages: [item('borrow', 'main', '借阅的内容')] })
  render(<App />)
  await screen.findByTestId('intro')
  const frame = (sessionId: string, at: number, tabId = 'peer') => ({
    type: 'active_session_changed' as const,
    sessionId,
    at,
    tabId,
    opId: tabId + at,
  })
  await act(async () => views.sync?.(frame('child', 10)))
  expect(await screen.findByTestId('work')).toBeVisible()
  const chain = {
    type: 'ancestor_chain_changed' as const,
    sessionId: 'child',
    at: 11,
    tabId: 'peer',
    opId: 'chain-1',
    chain: ['main'],
  }
  await act(async () => views.sync?.(chain))
  expect(await screen.findByTestId('borrow')).toHaveTextContent('借阅的内容')
  await act(async () => {
    views.sync?.(chain)
    views.sync?.(frame('main', 9))
    views.sync?.(frame('main', 12, 'local'))
    views.sync?.({ type: 'read_cursor_changed', opId: 'read-20', sessionId: 'child', at: 20, tabId: 'peer' })
    views.sync?.({ type: 'read_cursor_changed', opId: 'read-18', sessionId: 'child', at: 18, tabId: 'peer' })
    views.sync?.({ type: 'read_cursor_changed', opId: 'read-19', sessionId: 'child', at: 19 })
  })
  expect(api.getAllSessionMessages).toHaveBeenCalledTimes(1)
  expect(screen.getByTestId('selected')).toHaveTextContent('child')
  await act(async () => views.sync?.({ ...chain, opId: 'clear-chain', chain: [] }))
  expect(screen.queryByTestId('borrow')).toBeNull()
  expect(tabsync.publishTabSync).not.toHaveBeenCalledWith(
    expect.objectContaining({ type: 'active_session_changed' })
  )
})

it('草稿首次发送前无后台任务或投影，错误反馈展示且输入仍定位到原会话', async () => {
  vi.mocked(api.createSessionDraft)
    .mockRejectedValueOnce(new Error('草稿创建失败'))
    .mockResolvedValue({ id: 'draft' })
  vi.mocked(api.sendChat).mockResolvedValue({ messageId: 'sent' })
  render(<App />)
  await screen.findByTestId('intro')
  fireEvent.click(screen.getByText('添加草稿'))
  expect(await screen.findByText('草稿创建失败')).toBeVisible()
  fireEvent.click(screen.getByText('添加草稿'))
  await waitFor(() => expect(screen.getByTestId('selected')).toHaveTextContent('draft'))
  expect(api.createSessionDraft).toHaveBeenLastCalledWith('main', '新会话')
  expect(vi.mocked(api.getSpecProjection).mock.calls.some(([id]) => id === 'draft')).toBe(false)
  expect(vi.mocked(api.listSessionTasks).mock.calls.some(([id]) => id === 'draft')).toBe(false)
  fireEvent.click(screen.getByText('提交正文'))
  await waitFor(() =>
    expect(api.sendChat).toHaveBeenCalledWith('draft', '报销凭证', expect.any(String), undefined)
  )
  await waitFor(() =>
    expect(vi.mocked(api.getSpecProjection).mock.calls.some(([id]) => id === 'draft')).toBe(true)
  )
})

it('首条消息已发送但服务端树尚未刷新时，新会话仍挂在主会话下', async () => {
  vi.mocked(api.createSessionDraft).mockResolvedValueOnce({ id: 'first' }).mockResolvedValueOnce({ id: 'second' })
  vi.mocked(api.sendChat).mockResolvedValue({ messageId: 'sent' })
  render(<App />)
  await screen.findByTestId('intro')
  fireEvent.click(screen.getByText('添加草稿'))
  await waitFor(() => expect(screen.getByTestId('selected')).toHaveTextContent('first'))
  fireEvent.click(screen.getByText('提交正文'))
  await waitFor(() => expect(views.sidebar?.sessions.find(row => row.id === 'first')?.draft).toBe(false))
  fireEvent.click(screen.getByText('选择主会话'))
  await waitFor(() => expect(screen.getByTestId('selected')).toHaveTextContent('main'))
  fireEvent.click(screen.getByText('添加草稿'))
  await waitFor(() => expect(screen.getByTestId('selected')).toHaveTextContent('second'))
  expect(vi.mocked(api.createSessionDraft).mock.calls).toEqual([['main', '新会话'], ['main', '新会话']])
  expect(views.sidebar?.sessions.find(row => row.id === 'second')?.parentId).toBe('main')
})

it('同树重复创建复用草稿，迟到的创建确认尊重之后的主动会话切换', async () => {
  let finishCreation!: (value: unknown) => void
  const laterCreation = new Promise(resolve => { finishCreation = resolve })
  vi.mocked(api.createSessionDraft).mockResolvedValueOnce({ id: 'draft' }).mockReturnValueOnce(laterCreation)
  render(<App />)
  await screen.findByTestId('intro')
  fireEvent.click(screen.getByText('添加草稿'))
  await waitFor(() => expect(screen.getByTestId('selected')).toHaveTextContent('draft'))
  fireEvent.click(screen.getByText('添加草稿'))
  expect(vi.mocked(api.createSessionDraft).mock.calls).toEqual([['main', '新会话'], ['main', '新会话']])
  fireEvent.click(screen.getByText('选择子会话'))
  await screen.findByTestId('work')
  await act(async () => { finishCreation({ id: 'draft' }) })
  expect(views.sidebar?.sessions.filter(session => session.id === 'draft')).toHaveLength(1)
  expect(screen.getByTestId('selected')).toHaveTextContent('child')
})

it('新的草稿请求优先于迟到返回的创建确认', async () => {
  let finishOlderCreation!: (value: unknown) => void
  const olderCreation = new Promise(resolve => { finishOlderCreation = resolve })
  vi.mocked(api.createSessionDraft).mockReturnValueOnce(olderCreation).mockResolvedValueOnce({ id: 'draft-current' })
  render(<App />)
  await screen.findByTestId('intro')
  fireEvent.click(screen.getByText('添加草稿'))
  fireEvent.click(screen.getByText('添加草稿'))
  await waitFor(() => expect(screen.getByTestId('selected')).toHaveTextContent('draft-current'))
  await act(async () => { finishOlderCreation({ id: 'draft-older' }) })
  expect(views.sidebar?.sessions.some(session => session.id === 'draft-older')).toBe(false)
  expect(screen.getByTestId('selected')).toHaveTextContent('draft-current')
})

it('首条已确认送达后，只有后来发起的树读取可以报告该会话不存在', async () => {
  let finishOlderTree!: (value: api.SessionListPayload) => void
  const olderResponse = new Promise<api.SessionListPayload>(resolve => { finishOlderTree = resolve })
  vi.mocked(api.createSessionDraft).mockResolvedValue({ id: 'draft' })
  vi.mocked(api.sendChat).mockResolvedValue({ messageId: 'sent' })
  render(<App />)
  await screen.findByTestId('intro')
  fireEvent.click(screen.getByText('添加草稿'))
  await waitFor(() => expect(screen.getByTestId('selected')).toHaveTextContent('draft'))
  vi.mocked(api.listSessions).mockReturnValueOnce(olderResponse)
  fireEvent.click(screen.getByText('更新树'))
  fireEvent.click(screen.getByText('提交正文'))
  await waitFor(() => expect(views.sidebar?.sessions.find(session => session.id === 'draft')?.draft).toBe(false))
  await act(async () => { finishOlderTree({ tree }) })
  expect(screen.getByTestId('selected')).toHaveTextContent('draft')
  fireEvent.click(screen.getByText('更新树'))
  await screen.findByTestId('intro')
  expect(views.sidebar?.sessions.some(session => session.id === 'draft')).toBe(false)
})

it('更新的会话树确认选中会话已不存在，迟到的旧树不会将会话复活', async () => {
  let finishOlderTree!: (value: api.SessionListPayload) => void
  const olderResponse = new Promise<api.SessionListPayload>(resolve => { finishOlderTree = resolve })
  render(<App />)
  await screen.findByTestId('intro')
  fireEvent.click(screen.getByText('选择子会话'))
  await screen.findByTestId('work')
  const earlierTree = tree
  vi.mocked(api.listSessions).mockReturnValueOnce(olderResponse)
  fireEvent.click(screen.getByText('更新树'))
  tree = [{ ...root, children: [] }]
  fireEvent.click(screen.getByText('更新树'))
  await screen.findByTestId('intro')
  expect(views.sidebar?.sessions[0].children).toEqual([])
  await act(async () => { finishOlderTree({ tree: earlierTree }) })
  expect(views.sidebar?.sessions[0].children).toEqual([])
  expect(screen.getByTestId('selected')).toHaveTextContent('main')
})

it('侧栏写入失败保留当前会话，成功后拉新树；不允许对草稿和已归档行置顶', async () => {
  const ops = () => views.sidebar!
  vi.mocked(api.renameSession).mockRejectedValueOnce(new Error('同名')).mockResolvedValue({ ok: true })
  vi.mocked(api.pinSession).mockRejectedValueOnce(new Error('置顶失败')).mockResolvedValue({ ok: true })
  vi.mocked(api.archiveSession).mockRejectedValueOnce(new Error('归档失败')).mockResolvedValue({ ok: true })
  render(<App />)
  await screen.findByTestId('intro')
  await act(async () => {
    await expect(ops().onRename('child', '新档')).rejects.toThrow('同名')
  })
  expect(screen.getByText('同名')).toBeVisible()
  await act(async () => ops().onRename('child', '新档'))
  await act(async () => ops().onPin('child', true))
  expect(screen.getByText('置顶失败')).toBeVisible()
  await act(async () => ops().onPin('child', true))
  await act(async () => ops().onPin('child', false))
  expect(api.unpinSession).toHaveBeenCalledWith('child')
  await act(async () => ops().onArchive('child', true))
  expect(screen.getByText('归档失败')).toBeVisible()
  await act(async () => ops().onArchive('child', true))
  await act(async () => ops().onArchive('child', false))
  expect(api.unarchiveSession).toHaveBeenCalledWith('child')
  tree = [{ ...root, children: [{ ...child, archived: true }] }]
  await act(async () => ops().onRefresh())
  const pins = vi.mocked(api.pinSession).mock.calls.length
  await act(async () => ops().onPin('child', true))
  expect(api.pinSession).toHaveBeenCalledTimes(pins)
  expect(screen.getByTestId('selected')).toHaveTextContent('main')
})

it('任务完成与补发的事件按作用域更新已打开详情；重复步骤和重复轨迹各只应用一次', async () => {
  const openTask = { ...task, status: 'running', displayStatus: 'running' as const }
  vi.mocked(api.getTaskDetail).mockResolvedValue({
    ...detail,
    task: openTask,
    steps: [{ ...detail.steps[0], status: 'pending' }],
  })
  render(<App />)
  await screen.findByTestId('intro')
  await act(async () => inspector().onOpenTask?.(openTask))
  const source = vi.mocked(api.connectEvents).mock.calls.at(-1)![1]
  await act(async () => {
    const event = (type: string, eventId: number, data: Record<string, unknown>) =>
      source.onEvent?.({ type, id: 'task', eventId, data: { sessionId: 'main', ...data } })
    event('task.step', 100, { stepId: 's', stepSeq: 1, status: 'running' })
    event('task.trace', 101, { stepId: 's', traceSeq: 1, text: '账目对应', at: 2, category: 'observe' })
    event('task.trace', 102, { stepId: 's', traceSeq: 1, text: '重复', at: 3, category: 'observe' })
    event('task.progress', 103, { progress: 70 })
    event('task.progress', 104, { progress: 100, sessionId: 'child' })
  })
  expect(inspector().detail?.steps[0].status).toBe('running')
  expect(inspector().detail?.traces.map((t) => t.text)).toEqual(['账目对应'])
  expect(inspector().detail?.task.progress).toBe(70)
})

it('会话树刷新为空时取消选中项，清除任务、详情和祖先，空树不请求伪造的会话', async () => {
  render(<App />)
  await screen.findByTestId('intro')
  tree = []
  await act(async () => {
    await views.sidebar!.onRefresh()
  })
  await waitFor(() => expect(inspector().session).toBeNull())
  expect(screen.queryByTestId('intro')).toBeNull()
  expect(inspector().counts).toBeNull()
  expect(inspector().detail).toBeNull()
  expect(inspector().projection).toBeNull()
  expect(api.listMessages).not.toHaveBeenCalledWith('')
})

it('任务操作校验显示会话，服务失败回传给原按钮，切换后失效的响应不刷新新页', async () => {
  const task: TaskView = {
    id: 'one',
    sessionId: 'main',
    title: '盘点',
    status: 'failed',
    displayStatus: 'failed',
    mode: 'plan',
    createdAt: 1,
    updatedAt: 2,
  }
  render(<App />)
  await screen.findByTestId('intro')
  const write = inspector().onChangeListTask!
  await write({ ...task, sessionId: 'foreign' }, 'cancel')
  expect(api.changeTaskState).not.toHaveBeenCalled()
  vi.mocked(api.changeTaskState).mockRejectedValueOnce(new Error('暂不可重试'))
  await expect(write(task, 'retry')).rejects.toThrow('暂不可重试')
  let finish!: () => void
  vi.mocked(api.changeTaskState).mockImplementationOnce(
    () =>
      new Promise<void>((resolve) => {
        finish = resolve
      })
  )
  const result = write(task, 'retry')
  fireEvent.click(screen.getByText('选择子会话'))
  await screen.findByTestId('work')
  vi.mocked(api.listSessionTasks).mockClear()
  finish()
  await result
  expect(api.changeTaskState).toHaveBeenCalledWith('main', 'one', 'retry')
  expect(api.listSessionTasks).not.toHaveBeenCalled()
})

it('概览交付物优先打开预览，其次下载地址，旧文本只能当预格式内容展示、读取失败可见', async () => {
  const empty = { total: 0, items: [], hasMore: false }
  const spec = {
    sessionId: 'main',
    status: 'idle',
    revision: 1,
    updatedAt: 1,
    goal: null,
    constraints: [],
    inputs: [],
    tasks: { done: empty, running: empty, pending: empty },
    deliverables: {
      total: 3,
      hasMore: false,
      items: [
        { id: 'one', name: '报价单', previewUrl: '/preview', downloadUrl: '/download' },
        { id: 'two', name: '打包', downloadUrl: '/package' },
        { id: 'three', name: '备注' },
      ],
    },
    pendingConfirmations: { total: 0 },
  }
  vi.mocked(api.getSpecProjection).mockResolvedValue({ projection: spec, notModified: false })
  const doc = { write: vi.fn(), close: vi.fn() }
  const open = vi.spyOn(window, 'open').mockReturnValue({ document: doc } as unknown as Window)
  try {
    render(<App />)
    await screen.findByTestId('intro')
    await waitFor(() => expect(inspector().projection).toEqual(spec))
    await act(async () => inspector().onArtifactOpen?.('one'))
    expect(open).toHaveBeenCalledWith('/preview', '_blank', 'noopener,noreferrer')
    await act(async () => inspector().onArtifactOpen?.('two'))
    expect(open).toHaveBeenCalledWith('/package', '_blank', 'noopener,noreferrer')
    vi.mocked(api.getArtifactContent).mockResolvedValueOnce('税票 < A & B >')
    await act(async () => inspector().onArtifactOpen?.('three'))
    expect(doc.write).toHaveBeenCalledWith(expect.stringContaining('税票 &lt; A &amp; B &gt;'))
    expect(doc.close).toHaveBeenCalledOnce()
    vi.mocked(api.getArtifactContent).mockRejectedValueOnce(new Error('附件读取失败'))
    await act(async () => inspector().onArtifactOpen?.('three'))
    expect(inspector().error).toBe('附件读取失败')
  } finally {
    open.mockRestore()
  }
})
