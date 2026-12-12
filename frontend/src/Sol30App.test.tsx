import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import App, { ACTIVE_SESSION_KEY } from './app'
import * as api from './api'
import { listSessionFiles } from './fileApi'
import { dialogInJsdom } from '../testing/memory-fixture'
import { at, createSnapshot, projection } from './App.test-utils'
import type { Card, Message, TaskDetailPayload, TaskFile, TaskListPayload, TaskView } from './types'
import type { UIState } from './uiCommands'

vi.mock('./api', async (load) => ({
  ...await load<typeof import('./api')>(),
  archiveSession: vi.fn(),
  connectEvents: vi.fn(),
  createSessionDraft: vi.fn(),
  decideTaskConfirmation: vi.fn(),
  getAllSessionMessages: vi.fn(),
  getMetrics: vi.fn(),
  getPermissions: vi.fn(),
  getSessionDeliverables: vi.fn(),
  getSpecProjection: vi.fn(),
  getStats: vi.fn(),
  getTaskDetail: vi.fn(),
  getTaskGraph: vi.fn(),
  listMessages: vi.fn(),
  listSessions: vi.fn(),
  listSessionTasks: vi.fn(),
  markSessionRead: vi.fn(),
  renameSession: vi.fn(),
  request: vi.fn(),
  resumeTask: vi.fn(),
  sendChat: vi.fn(),
  submitCardAction: vi.fn(),
  unarchiveSession: vi.fn(),
}))
vi.mock('./workbench/view-model', async (load) => ({
  ...await load<typeof import('./workbench/view-model')>(),
  viewRequest: vi.fn(async () => ({ views: [] })),
}))
vi.mock('./fileApi', async (load) => ({
  ...await load<typeof import('./fileApi')>(),
  listSessionFiles: vi.fn(async () => []),
  listUserDeliverables: vi.fn(async () => ({ deliverables: [], hasMore: false })),
}))
vi.mock('./tabsync', async (load) => ({
  ...await load<typeof import('./tabsync')>(),
  publishTabSync: vi.fn(),
  useTabSync: vi.fn(),
}))

let data: ReturnType<typeof createSnapshot>
const originalScrollIntoView = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollIntoView')
const scrollIntoView = vi.fn()
const stop = vi.fn()
const close = vi.fn()

beforeEach(() => {
  vi.resetAllMocks()
  vi.useFakeTimers({ now: at })
  window.localStorage.clear()
  window.sessionStorage.clear()
  data = createSnapshot()
  Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', { configurable: true, value: scrollIntoView })
  vi.mocked(api.listSessions).mockImplementation(async () => ({ tree: data.tree, notModified: false }))
  vi.mocked(api.listMessages).mockImplementation(async (id) => ({ messages: data.messages[id] ?? [] }))
  vi.mocked(api.getAllSessionMessages).mockImplementation(async (id) => ({ messages: data.ancestor[id] ?? data.messages[id] ?? [] }))
  vi.mocked(api.getStats).mockResolvedValue({ totals: { tokens: 1200, messages: 3, tasks: 0 } })
  vi.mocked(api.getSpecProjection).mockImplementation(async (id) => ({ projection: projection(id), notModified: false }))
  vi.mocked(api.getPermissions).mockResolvedValue({})
  vi.mocked(api.listSessionTasks).mockResolvedValue({ tasks: [], total: 0, hasMore: false, counts: { all: 0, pending: 0, running: 0, done: 0, failed: 0 } })
  vi.mocked(api.getSessionDeliverables).mockResolvedValue({ groups: [], total: 0, fileCount: 0, hasMore: false })
  vi.mocked(api.request).mockResolvedValue({ followups: [] })
  vi.mocked(api.connectEvents).mockReturnValue({ stop, close })
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
  if (originalScrollIntoView) Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', originalScrollIntoView)
  else Reflect.deleteProperty(HTMLElement.prototype, 'scrollIntoView')
})

async function openApp(sessionId = 'main') {
  localStorage.setItem(ACTIVE_SESSION_KEY, sessionId)
  await act(async () => { render(<App />) })
}

async function advance(ms = 0) {
  await act(async () => { await vi.advanceTimersByTimeAsync(ms) })
}

function row(id: string) {
  const item = document.querySelector<HTMLElement>(`.session-row[data-session-id="${id}"]`)
  if (!item) throw new Error(`找不到会话 ${id}`)
  return item
}

async function select(id: string) {
  await act(async () => { fireEvent.click(row(id)) })
}

function socket(sessionId: string) {
  const pair = vi.mocked(api.connectEvents).mock.calls.slice().reverse().find(([id]) => id === sessionId)
  if (!pair) throw new Error(`找不到会话 ${sessionId} 的事件订阅`)
  return pair[1]
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

it('界面动作的重连核对更新当前会话主题布局，历史快照与旧订阅不会改变面板和页面', async () => {
  const initial = deferred<UIState>()
  let reads = 0
  vi.mocked(api.request).mockImplementation(async input => {
    if (input === '/api/ui/state?sessionId=main') {
      if (++reads === 1) return initial.promise
      return { sessionId: 'main', revision: 8, theme: 'system', themeRevision: 8, layout: 'compact',
        changed: 'page', page: 'settings' }
    }
    if (input === '/api/ui/state?sessionId=child') return { sessionId: 'child', revision: 0 }
    return { followups: [] }
  })
  await openApp()
  const mainSocket = socket('main')
  const nav = within(screen.getByRole('navigation', { name: '页面' }))
  const inspector = () => document.querySelector('aside.inspector')
  const currentPanel = () => screen.getByRole('region', { name: '当前会话消息' })
  const emit = async (handlers: ReturnType<typeof socket>, data: Record<string, unknown>) => {
    await act(async () => { handlers.onEvent?.({ type: 'ui.state.changed', id: '', data }) })
  }

  await emit(mainSocket, { sessionId: 'main', revision: 5, theme: 'dark', themeRevision: 5, changed: 'theme' })
  expect(document.documentElement.dataset.theme).toBe('dark')
  await act(async () => { initial.resolve({ sessionId: 'main', revision: 4, theme: 'light', themeRevision: 4 }) })
  expect(document.documentElement.dataset.theme).toBe('dark')
  await emit(mainSocket, { sessionId: 'main', revision: 6, theme: 'dark', themeRevision: 5,
    changed: 'panel', panel: 'deliverables' })
  expect(inspector()).toHaveAttribute('data-tab', 'deliverables')
  expect(inspector()).toHaveAttribute('data-collapsed', 'false')

  await act(async () => { mainSocket.onSubscribed?.() })
  expect(reads).toBe(2)
  expect(document.documentElement.dataset.theme).toBe('light')
  expect(currentPanel()).toHaveClass('is-compact')
  expect(nav.getByRole('button', { name: '对话' })).toHaveClass('is-active')
  expect(inspector()).toHaveAttribute('data-tab', 'deliverables')
  await emit(mainSocket, { sessionId: 'main', revision: 7, changed: 'panel', panel: 'deliverables' })
  expect(inspector()).toHaveAttribute('data-collapsed', 'false')

  await select('child')
  await emit(mainSocket, { sessionId: 'main', revision: 9, changed: 'page', page: 'workbench' })
  expect(nav.getByRole('button', { name: '对话' })).toHaveClass('is-active')
  expect(row('child')).toHaveAttribute('aria-current', 'page')
  expect(currentPanel()).not.toHaveClass('is-compact')
})

it('后台会话实时未读提示在慢树响应前出现，并由服务端已读游标挡住迟到帧', async () => {
  const oldTree = deferred<api.SessionListPayload>()
  const oldUnreadTree = deferred<api.SessionListPayload>()
  const read = deferred<{ position: { at: number; order: number } }>()
  const message = { at: at + 10, order: 2 }
  await openApp()
  const main = socket('main')
  vi.mocked(api.listSessions).mockReturnValueOnce(oldTree.promise)
  fireEvent.click(screen.getByRole('button', { name: '刷新会话' }))
  act(() => main.onEvent?.({ type: 'session_unread', id: 'child', data: { position: message } }))
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
  act(() => main.onEvent?.({ type: 'session_unread', id: 'main', data: { position: message } }))
  expect(within(row('main')).queryByLabelText('未读')).toBeNull()

  await act(async () => oldTree.resolve({ tree: data.tree, notModified: false }))
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
  const beforeRead = structuredClone(data.tree)
  beforeRead[0].children![0].hasUnread = true
  vi.mocked(api.listSessions).mockReturnValueOnce(oldUnreadTree.promise)
  fireEvent.click(screen.getByRole('button', { name: '刷新会话' }))
  vi.mocked(api.markSessionRead).mockImplementation((id) => id === 'child' ? read.promise : Promise.resolve())
  await select('child')
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
  await act(async () => read.resolve({ position: message }))
  expect(within(row('child')).queryByLabelText('未读')).toBeNull()
  await act(async () => oldUnreadTree.resolve({ tree: beforeRead, notModified: false }))
  expect(within(row('child')).queryByLabelText('未读')).toBeNull()
  await select('main')
  const reopened = socket('main')
  act(() => reopened.onEvent?.({ type: 'session_unread', id: 'child', data: { position: message } }))
  expect(within(row('child')).queryByLabelText('未读')).toBeNull()
  act(() => reopened.onEvent?.({ type: 'session_unread', id: 'child', data: { position: { ...message, order: 3 } } }))
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
  act(() => reopened.onEvent?.({ type: 'session_read', id: 'child', data: { position: message } }))
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
})

it('切走后尚未送达的标读成功回执不能覆盖同一毫秒后来写入的未读消息', async () => {
  const read = deferred<{ position: { at: number; order: number } }>()
  const first = { at: at + 10, order: 2 }
  await openApp()
  act(() => socket('main').onEvent?.({ type: 'session_unread', id: 'child', data: { position: first } }))
  vi.mocked(api.markSessionRead).mockImplementation(id => id === 'child' ? read.promise : Promise.resolve())
  await select('child')
  expect(api.markSessionRead).toHaveBeenCalledWith('child')
  await select('main')
  act(() => socket('main').onEvent?.({ type: 'session_unread', id: 'child', data: { position: { ...first, order: 3 } } }))
  await act(async () => read.resolve({ position: first }))
  expect(row('main')).toHaveAttribute('aria-current', 'page')
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
})

it('按标题搜索可重试、去重，未读点跟随进入会话和实时会话树，旧查询无法覆盖新词', async () => {
  const child = data.tree[0].children![0]
  child.hasUnread = true
  const slow = deferred<api.SessionListPayload>()
  let fail = true
  let notModified = false
  vi.mocked(api.listSessions).mockImplementation(async (query) => {
    if (query === '主') return slow.promise
    if (query) {
      if (fail) throw new Error('标题查询暂不可用')
      return { sessions: [{ ...child, hasUnread: true }, child], notModified }
    }
    return { tree: data.tree, notModified: false }
  })
  vi.mocked(api.markSessionRead).mockImplementation(async (id) => {
    if (id === child.id) child.hasUnread = false
  })
  await openApp()
  const search = screen.getByRole('textbox', { name: '搜索会话' })
  fireEvent.change(search, { target: { value: '主' } })
  await advance(250)
  fireEvent.change(search, { target: { value: ' 子 ' } })
  await advance(249)
  expect(api.listSessions).not.toHaveBeenCalledWith('子')
  await advance(1)
  expect(screen.getByText('搜索失败，请重试')).toBeVisible()
  expect(screen.getByText('标题查询暂不可用')).toBeVisible()
  expect(screen.queryByText('没有匹配的会话')).toBeNull()

  fail = false
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  await advance(250)
  expect(screen.getByLabelText('当前可见 1 个会话')).toHaveTextContent('1')
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
  await select('child')
  expect(within(row('child')).queryByLabelText('未读')).toBeNull()
  expect(screen.getByText('子会话消息')).toBeVisible()
  expect(api.markSessionRead).toHaveBeenLastCalledWith('child')
  await act(async () => { slow.resolve({ sessions: data.tree, notModified: false }) })
  expect(screen.getByLabelText('当前可见 1 个会话')).toHaveTextContent('1')

  const watch = socket('child')
  vi.mocked(api.listSessions).mockClear()
  vi.mocked(api.getStats).mockClear()
  child.hasUnread = true
  act(() => watch.onEvent?.({ type: 'session_unread', id: 'child' }))
  await advance(150)
  act(() => watch.onEvent?.({ type: 'session_unread', id: 'child' }))
  await advance(299)
  expect(api.listSessions).not.toHaveBeenCalled()
  expect(api.getStats).toHaveBeenCalledTimes(1)
  await advance(1)
  expect(vi.mocked(api.listSessions).mock.calls).toEqual([[], ['子']])
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
  expect(search).toHaveValue(' 子 ')

  notModified = true
  child.hasUnread = false
  await act(async () => { watch.onEvent?.({ type: 'session_read', id: 'child' }) })
  expect(within(row('child')).queryByLabelText('未读')).toBeNull()
  expect(row('child')).toHaveAttribute('aria-current', 'page')
  fireEvent.change(search, { target: { value: '' } })
  expect(row('main')).toBeVisible()
})

it('切会话后只显示当前消息，标记已读失败仍保留未读点，重新进入成功后才清除', async () => {
  const child = data.tree[0].children![0]
  child.hasUnread = true
  let childReads = 0
  vi.mocked(api.markSessionRead).mockImplementation(async (id) => {
    if (id === child.id && ++childReads === 1) throw new Error('读游标暂不可用')
  })
  await openApp()
  expect(screen.getByText('主会话消息')).toBeVisible()
  expect(within(row('main')).queryByLabelText('未读')).toBeNull()
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
  await select('child')
  expect(row('child')).toHaveAttribute('aria-current', 'page')
  expect(row('main')).not.toHaveAttribute('aria-current')
  expect(screen.getByText('子会话消息')).toBeVisible()
  expect(screen.queryByText('主会话消息')).toBeNull()
  expect(screen.getByRole('alert')).toHaveTextContent('标记已读失败：读游标暂不可用')
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
  fireEvent.click(screen.getByRole('alert'))
  await select('main')
  await select('child')
  expect(childReads).toBe(2)
  expect(within(row('child')).queryByLabelText('未读')).toBeNull()
  expect(screen.queryByRole('alert')).toBeNull()
})

it('逐层借阅历史，413 可重试且 403 仅提示，空层可越过，加载后保留当前会话与时间轴定位', async () => {
  data.ancestor.child = []
  vi.mocked(api.getAllSessionMessages)
    .mockRejectedValueOnce(new Error('读取失败 413'))
    .mockRejectedValueOnce(new Error('读取失败 403'))
  await openApp('grand')
  const ancestor = (title: string) => screen.getByRole('button', { name: `显示上级会话：${title}` })
  await act(async () => { fireEvent.click(ancestor('子会话')) })
  expect(screen.getByRole('alert')).toHaveTextContent('消息过多，暂不能完整加载')
  await act(async () => { fireEvent.click(ancestor('子会话')) })
  expect(screen.getByText('无权读取该上级会话')).toHaveAttribute('role', 'status')
  expect(screen.queryByText('子会话消息')).toBeNull()
  vi.mocked(api.sendChat).mockResolvedValue({ messageId: 'permitted' })
  fireEvent.change(screen.getByRole('textbox', { name: '消息输入框' }), { target: { value: '继续本会话' } })
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: '发送' })) })
  expect(api.sendChat).toHaveBeenCalledExactlyOnceWith('grand', '继续本会话', expect.any(String), undefined)
  expect(screen.getByText('无权读取该上级会话')).toBeVisible()
  await act(async () => { fireEvent.click(ancestor('子会话')) })
  expect(screen.queryByText('无权读取该上级会话')).toBeNull()
  await act(async () => { fireEvent.click(ancestor('主会话')) })
  expect(screen.getByText('主会话消息')).toBeVisible()
  expect(screen.getByText('孙会话消息')).toBeVisible()
  expect(row('grand')).toHaveAttribute('aria-current', 'page')
  expect(vi.mocked(api.getAllSessionMessages).mock.calls).toEqual([['child'], ['child'], ['child'], ['main']])
  const timeline = screen.getByRole('navigation', { name: '消息时间轴' })
  const tick = within(timeline).getAllByRole('button')[0]
  fireEvent.click(tick)
  expect(tick).toHaveAttribute('aria-current', 'true')
  expect(scrollIntoView).toHaveBeenCalledWith({ behavior: 'smooth', block: 'start' })
})

it('切换会话时丢弃在途祖先响应，返回后重新借阅且滚动位置恢复', async () => {
  const pending = deferred<{ messages: Message[] }>()
  vi.mocked(api.getAllSessionMessages).mockReturnValueOnce(pending.promise)
  await openApp('child')
  const scroller = document.querySelector<HTMLElement>('.conversation-scroll')!
  Object.defineProperties(scroller, { scrollHeight: { value: 900 }, clientHeight: { value: 300 } })
  scroller.scrollTop = 117
  fireEvent.scroll(scroller)
  fireEvent.click(screen.getByRole('button', { name: '显示上级会话：主会话' }))
  expect(screen.getByRole('button', { name: '显示上级会话：主会话' })).toBeDisabled()
  await select('grand')
  await act(async () => { pending.resolve({ messages: data.messages.main }) })
  expect(screen.queryByText('主会话消息')).toBeNull()
  expect(screen.getByText('孙会话消息')).toBeVisible()
  await select('child')
  await advance(34)
  expect(scroller.scrollTop).toBe(117)
  expect(screen.queryByText('主会话消息')).toBeNull()
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: '显示上级会话：主会话' })) })
  expect(screen.getByText('主会话消息')).toBeVisible()
  expect(screen.getByText('子会话消息')).toBeVisible()
})

it('流式消息按会话和序号合并，旧协议回查历史后才显示，远端撤回后旧帧不能复活', async () => {
  await openApp()
  const previous = socket('main')
  await select('child')
  const current = socket('child')
  vi.mocked(api.listMessages).mockClear()
  act(() => {
    previous.onDelta({ id: 'old', sessionId: 'main', delta: '旧连接的回复' })
    current.onDelta({ id: 'foreign', sessionId: 'grand', delta: '其他会话的回复' })
    current.onDelta({ id: 'unscoped', delta: '归属未知的回复' })
  })
  expect(screen.queryByText(/旧连接|其他会话|归属未知/)).toBeNull()
  await advance(299)
  expect(api.listMessages).not.toHaveBeenCalled()
  await advance(1)
  expect(api.listMessages).toHaveBeenCalledExactlyOnceWith('child')

  const user = data.messages.child[0]
  act(() => {
    current.onDelta({ id: user.id, delta: user.text, seq: 1 })
    current.onDelta({ id: 'reply', sessionId: 'child', delta: '核查', seq: 4 })
    current.onDelta({ id: 'reply', sessionId: 'child', delta: '重复内容', seq: 4 })
    current.onDelta({ id: 'reply', sessionId: 'child', delta: '已开始', seq: 5 })
    current.onMessageCreated?.({ id: 'reply', sessionId: 'child', role: 'agent', text: '旧正文', status: 'streaming', at: at + 5, sequence: 2 })
  })
  expect(screen.getByText('核查已开始')).toBeVisible()
  expect(screen.getByText('子会话消息')).toBeVisible()
  expect(screen.queryByText(/重复内容|旧正文/)).toBeNull()
  const reply = document.querySelector('[data-message-id="reply"]')
  expect(reply?.querySelector('.stream-caret')).toBeInTheDocument()

  vi.mocked(api.getSpecProjection).mockClear()
  act(() => current.onEvent?.({ type: 'reply.retracted', id: 'reply' }))
  expect(screen.getByText('回复已停止。')).toBeVisible()
  expect(screen.queryByText('核查已开始')).toBeNull()
  act(() => current.onDelta({ id: 'reply', sessionId: 'child', delta: '晚到正文', seq: 6 }))
  expect(screen.queryByText('晚到正文')).toBeNull()
  await advance(250)
  expect(api.getSpecProjection).toHaveBeenCalledExactlyOnceWith('child', 3)
})

it('实时订阅错误可关闭，本会话重连会恢复历史，非本会话事件不会刷新跟进事项', async () => {
  await openApp()
  const events = socket('main')
  act(() => events.onError?.('游标不可用'))
  const toast = screen.getByRole('alert')
  expect(toast).toHaveTextContent('实时订阅失败：游标不可用')
  fireEvent.click(toast)
  expect(screen.queryByRole('alert')).toBeNull()
  const baseline = vi.mocked(api.request).mock.calls.length
  await act(async () => { events.onEvent?.({ type: 'followup.updated', id: 'other', data: { sourceSessionId: 'other' } }) })
  expect(api.request).toHaveBeenCalledTimes(baseline)
  await act(async () => { events.onEvent?.({ type: 'followup.updated', id: 'main', data: { childSessionId: 'main' } }) })
  expect(api.request).toHaveBeenCalledTimes(baseline + 1)
  vi.mocked(api.listMessages).mockClear()
  act(() => events.onStatus('reconnecting'))
  expect(within(screen.getByRole('contentinfo')).getByText('重连中')).toBeVisible()
  await act(async () => { events.onStatus('open') })
  expect(screen.getByText('已连接')).toBeVisible()
  expect(api.listMessages).toHaveBeenCalledExactlyOnceWith('main')
})

it('浏览旧消息时显示新消息计数，返回底部后清除，回复失败仅把同会话原文填回输入框', async () => {
  data.messages.main.push({ id: 'failed', sessionId: 'main', role: 'agent', text: '', at: at + 2, status: 'error' })
  await openApp()
  const scroller = document.querySelector<HTMLElement>('.conversation-scroll')!
  Object.defineProperties(scroller, { scrollHeight: { value: 840 }, clientHeight: { value: 300 } })
  scroller.scrollTop = 100
  fireEvent.scroll(scroller)
  const newest = { id: 'fresh', sessionId: 'main', role: 'agent', text: '新到账的凭证', at: at + 3, status: 'done' } as const
  act(() => socket('main').onMessageCreated?.(newest))
  expect(screen.getByText('新到账的凭证')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '回到底部 · 1 条新消息' }))
  await advance(34)
  expect(scroller.scrollTop).toBe(840)
  expect(screen.queryByRole('button', { name: /回到底部/ })).toBeNull()
  const failed = document.querySelector<HTMLElement>('[data-message-id="failed"]')!
  fireEvent.click(within(failed).getByRole('button', { name: '重试' }))
  const composer = screen.getByRole('textbox', { name: '消息输入框' })
  expect(composer).toHaveValue('主会话消息')
  expect(composer).toHaveFocus()
  expect(api.sendChat).not.toHaveBeenCalled()
})

it('回复卡发送失败保留字段可重试，归档后可读原文且无法二次提交，恢复后才可编辑', async () => {
  const card: Card = {
    id: 'approval', sessionId: 'child', messageId: 'question', status: 'active', version: 1,
    schema: { title: '补充凭证', blocks: [{ id: 'form', type: 'form', props: { fields: [{ kind: 'textarea', label: '说明', name: 'note' }] }, actions: [{ id: 'save', label: '保存' }] }] },
  }
  data.messages.child.push({ id: 'question', sessionId: 'child', role: 'agent', text: '请补充', at: at + 4, status: 'done', cards: [card] })
  vi.mocked(api.submitCardAction).mockRejectedValueOnce(new Error('提交暂不可用')).mockResolvedValue({ ok: true })
  const child = data.tree[0].children![0]
  vi.mocked(api.archiveSession).mockImplementation(async () => { child.archived = true })
  vi.mocked(api.unarchiveSession)
    .mockRejectedValueOnce(new Error('恢复服务暂不可用'))
    .mockImplementation(async () => { child.archived = false })
  await openApp('child')
  const cardIn = () => within(document.querySelector<HTMLElement>('[data-kind="card"]')!)
  const note = cardIn().getByRole('textbox', { name: '说明' })
  fireEvent.change(note, { target: { value: '费用分摊为两笔' } })
  await act(async () => { fireEvent.click(cardIn().getByRole('button', { name: '确认' })) })
  expect(cardIn().getByRole('alert')).toHaveTextContent('提交暂不可用')
  expect(note).toHaveValue('费用分摊为两笔')
  await act(async () => { fireEvent.click(cardIn().getByRole('button', { name: '重试' })) })
  expect(cardIn().queryByRole('alert')).toBeNull()
  expect(vi.mocked(api.submitCardAction).mock.calls).toEqual([
    ['approval', 'save', { note: '费用分摊为两笔' }], ['approval', 'save', { note: '费用分摊为两笔' }],
  ])
  vi.mocked(api.getSpecProjection).mockClear()
  fireEvent.click(within(row('child')).getByRole('button', { name: '会话操作' }))
  await act(async () => { fireEvent.click(within(row('child')).getByRole('button', { name: '归档' })) })
  expect(api.archiveSession).toHaveBeenCalledExactlyOnceWith('child')
  expect(api.getSpecProjection).toHaveBeenCalledWith('child', 3)
  expect(screen.getByText('已归档 · 只读')).toBeVisible()
  expect(note).toBeDisabled()
  expect(cardIn().getByRole('button', { name: '确认' })).toBeDisabled()
  expect(screen.getByRole('textbox', { name: '消息输入框' })).toBeDisabled()
  fireEvent.click(screen.getByRole('button', { name: '显示归档' }))
  fireEvent.click(within(row('child')).getByRole('button', { name: '会话操作' }))
  await act(async () => { fireEvent.click(within(row('child')).getByRole('button', { name: '恢复' })) })
  expect(screen.getByRole('alert')).toHaveTextContent('恢复服务暂不可用')
  expect(row('child')).toHaveAttribute('data-archived', '1')
  expect(note).toBeDisabled()
  fireEvent.click(within(row('child')).getByRole('button', { name: '会话操作' }))
  await act(async () => { fireEvent.click(within(row('child')).getByRole('button', { name: '恢复' })) })
  expect(vi.mocked(api.unarchiveSession).mock.calls).toEqual([['child'], ['child']])
  expect(row('child')).toHaveAttribute('data-archived', '0')
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.getByRole('textbox', { name: '消息输入框' })).toBeEnabled()
  expect(note).toBeEnabled()
})

it('新建失败不换会话或插入重复行，重试后首条发送物化草稿并开放侧栏菜单', async () => {
  vi.mocked(api.createSessionDraft)
    .mockRejectedValueOnce(new Error('新建服务暂不可用'))
    .mockResolvedValue({ session: { sessionId: 'created' } })
  vi.mocked(api.sendChat).mockImplementation(async (sessionId, text) => {
    data.messages[sessionId] = [{ id: 'first', sessionId, role: 'user', text, at, status: 'done' }]
    return { messageId: 'first' }
  })
  await openApp()
  vi.mocked(api.getSpecProjection).mockClear()
  const create = () => screen.getAllByRole('button', { name: '新建会话' })[0]
  const rowsBefore = document.querySelectorAll('.session-row').length
  await act(async () => { fireEvent.click(create()) })
  expect(screen.getByRole('alert')).toHaveTextContent('新建服务暂不可用')
  expect(row('main')).toHaveAttribute('aria-current', 'page')
  expect(document.querySelectorAll('.session-row')).toHaveLength(rowsBefore)
  await act(async () => { fireEvent.click(create()) })
  expect(vi.mocked(api.createSessionDraft).mock.calls).toEqual(Array(2).fill(['main', '新会话']))
  expect(document.querySelectorAll('.session-row[data-session-id="created"]')).toHaveLength(1)
  expect(screen.queryByRole('alert')).toBeNull()
  expect(row('created')).toHaveAttribute('aria-current', 'page')
  expect(within(row('created')).queryByRole('button', { name: '会话操作' })).toBeNull()
  expect(api.getSpecProjection).not.toHaveBeenCalledWith('created', 3)
  fireEvent.change(screen.getByRole('textbox', { name: '消息输入框' }), { target: { value: '第一笔台账' } })
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: '发送' })) })
  expect(api.sendChat).toHaveBeenCalledExactlyOnceWith('created', '第一笔台账', expect.any(String), undefined)
  expect(api.getSpecProjection).toHaveBeenCalledWith('created', 3)
  expect(screen.getByText('第一笔台账')).toBeVisible()
  expect(within(row('created')).getByRole('button', { name: '会话操作' })).toBeEnabled()
})

function task(id: string, title: string, sessionId = 'main', details: Partial<TaskView> = {}): TaskView {
  return { id, title, sessionId, mode: 'plan', displayStatus: 'done', status: 'done', createdAt: at, updatedAt: at, ...details }
}

function taskPage(tasks: TaskView[], rest: Partial<TaskListPayload> = {}): TaskListPayload {
  const counts = { all: tasks.length, pending: 0, running: 0, done: 0, failed: 0 }
  for (const item of tasks) counts[item.displayStatus]++
  return { tasks, counts, total: tasks.length, hasMore: false, ...rest }
}

function taskDetail(item: TaskView, extra: Partial<TaskDetailPayload> = {}): TaskDetailPayload {
  return { task: item, steps: [], traces: [], deliverables: [], tracesHasMore: false, ...extra }
}

function inspector() {
  return within(screen.getByRole('complementary', { name: '会话右栏' }))
}

it('右栏首取失败只显示错误，重试同一会话后才显示投影任务', async () => {
  const value = projection('main')
  value.tasks.done = { total: 1, items: [{ id: 'projection-task', title: '已核对台账', state: 'done', updatedAt: at }], hasMore: false }
  let attempts = 0
  vi.mocked(api.getSpecProjection).mockImplementation(async (id, limit) => {
    if (id !== 'main' || limit !== 3) return { projection: projection(id), notModified: false }
    if (++attempts === 1) throw new Error('投影暂时离线')
    return { projection: value, notModified: false }
  })
  const inspectorRequests = () => vi.mocked(api.getSpecProjection).mock.calls.filter(([, limit]) => limit === 3)
  await openApp()
  const panel = inspector()
  expect(panel.getByRole('alert')).toHaveTextContent('投影暂时离线')
  expect(panel.queryByRole('button', { name: /已核对台账/ })).toBeNull()
  expect(inspectorRequests()).toEqual([['main', 3]])
  act(() => socket('main').onSubscribed?.())
  await advance(300)
  expect(inspectorRequests()).toEqual([['main', 3]])
  expect(panel.getByRole('alert')).toHaveTextContent('投影暂时离线')
  await act(async () => { fireEvent.click(panel.getByRole('button', { name: '重试' })) })
  expect(inspectorRequests()).toEqual([['main', 3], ['main', 3]])
  expect(panel.queryByRole('alert')).toBeNull()
  expect(panel.getByRole('button', { name: /已核对台账/ })).toBeVisible()
})

it('订阅确认时首屏仍在读取，成功后才补读投影，重连后继续同步', async () => {
  const first = deferred<api.SpecProjectionResult>()
  const goals = ['订阅后补回遗漏目标', '重连后读回新目标']
  let reads = 0
  vi.mocked(api.getSpecProjection).mockImplementation(async (id, limit) => {
    if (id !== 'main' || limit !== 3) return { projection: projection(id), notModified: false }
    const index = reads++
    if (index === 0) return first.promise
    return { projection: { ...projection(id), goal: goals[index - 1] }, notModified: false }
  })
  await openApp()
  expect(inspector().getByText('右栏加载中…')).toBeVisible()
  const subscription = socket('main')
  act(() => subscription.onSubscribed?.())
  await advance(300)
  expect(reads).toBe(1)
  await act(async () => { first.resolve({ projection: projection('main'), notModified: false }) })
  expect(reads).toBe(2)
  expect(inspector().getByText(goals[0])).toBeVisible()

  act(() => {
    subscription.onStatus('reconnecting')
    subscription.onStatus('open')
    subscription.onSubscribed?.()
  })
  await advance(300)
  expect(reads).toBe(3)
  expect(inspector().getByText(goals[1])).toBeVisible()
})

it.each(['first-pending', 'retry-pending', 'retry-ready'] as const)('首个确认落在 %s 时手动重试仍是唯一第二次读取', async (ackAt) => {
  const initial = deferred<api.SpecProjectionResult>()
  const retry = deferred<api.SpecProjectionResult>()
  let reads = 0
  vi.mocked(api.getSpecProjection).mockImplementation(async (id, limit) => {
    if (id !== 'main' || limit !== 3) return { projection: projection(id), notModified: false }
    return ++reads === 1 ? initial.promise : retry.promise
  })
  await openApp()
  const acknowledge = () => act(() => socket('main').onSubscribed?.())
  if (ackAt === 'first-pending') acknowledge()
  await act(async () => { initial.reject(new Error('首次投影读取失败')) })
  expect(inspector().getByRole('alert')).toHaveTextContent('首次投影读取失败')
  fireEvent.click(inspector().getByRole('button', { name: '重试' }))
  expect(reads).toBe(2)
  if (ackAt === 'retry-pending') acknowledge()
  const recovered = { projection: { ...projection('main'), goal: '手动恢复投影' }, notModified: false }
  await act(async () => { retry.resolve(recovered) })
  if (ackAt === 'retry-ready') acknowledge()
  await advance(300)
  expect(reads).toBe(2)
  expect(inspector().getByText('手动恢复投影')).toBeVisible()
  expect(inspector().queryByRole('alert')).toBeNull()
})

it('概览跳到完整任务列表，执行分组补取失败仅影响该组，恢复后跳到原消息', async () => {
  const tasks = ['核对凭证', '清洗数据', '匹配商户', '验证合计', '生成稽核结果'].map((title, i) => task(`t${i}`, title))
  data.messages.main.push({ id: 'source', sessionId: 'main', role: 'user', text: '请生成稽核结果', at: at + 2, status: 'done' })
  const items = tasks.map((item) => ({ id: item.id, title: item.title, state: 'done', updatedAt: at, messageId: item.id === 't4' ? 'source' : undefined }))
  let expanded = 0
  vi.mocked(api.getSpecProjection).mockImplementation(async (id, limit = 3) => {
    if (limit === 50 && ++expanded === 1) throw new Error('分组读取失败')
    const value = projection(id)
    if (id === 'main') value.tasks.done = { total: items.length, items: items.slice(0, limit), hasMore: limit < items.length }
    return { notModified: false, projection: value }
  })
  vi.mocked(api.listSessionTasks).mockResolvedValue(taskPage(tasks))
  await openApp()
  expect(inspector().getByRole('button', { name: /核对凭证/ })).toBeVisible()
  expect(inspector().queryByRole('button', { name: /匹配商户/ })).toBeNull()
  fireEvent.click(inspector().getByRole('button', { name: '还有 3 个' }))
  expect(inspector().getByRole('button', { name: /匹配商户/ })).toBeVisible()
  await advance(1200)
  fireEvent.click(inspector().getByRole('button', { name: '按执行状态分组' }))
  const groups = within(inspector().getByRole('region', { name: '按执行状态分组' }))
  await act(async () => { fireEvent.click(groups.getByRole('button', { name: /已完成\s*3\/5/ })) })
  expect(groups.getByRole('alert')).toHaveTextContent('分组读取失败')
  for (const item of items.slice(0, 3)) expect(groups.getByRole('button', { name: new RegExp(item.title) })).toBeVisible()
  for (const item of items.slice(3)) expect(groups.queryByRole('button', { name: new RegExp(item.title) })).toBeNull()
  expect(groups.getByRole('button', { name: /已完成\s*3\/5/ })).toHaveAttribute('aria-expanded', 'true')
  expect(groups.getByRole('button', { name: /进行中\s*0\/0/ })).toBeVisible()
  await act(async () => { fireEvent.click(groups.getByRole('button', { name: '重试' })) })
  expect(groups.queryByRole('alert')).toBeNull()
  expect(groups.getByRole('button', { name: /已完成\s*5\/5/ })).toHaveAttribute('aria-expanded', 'true')
  expect(vi.mocked(api.getSpecProjection).mock.calls.filter(([, limit]) => limit === 50)).toEqual([['main', 50], ['main', 50]])
  fireEvent.click(groups.getByRole('button', { name: /生成稽核结果/ }))
  expect(document.querySelector('[data-timeline-message="source"]')).toHaveFocus()
  expect(document.querySelector('[data-message-id="source"]')).toHaveClass('is-flash')
  await advance(1200)
  expect(document.querySelector('[data-message-id="source"]')).not.toHaveClass('is-flash')
  expect(api.getTaskDetail).not.toHaveBeenCalled()
})

it('并发发生的两组补取失败可各自重试，晚到的订阅首屏不会缩回已补齐的列表', async () => {
  const states = ['done', 'pending'] as const
  const items = states.flatMap((state) => Array.from({ length: 4 }, (_, index) => ({
    ...task(`${state}-${index}`, `${state}任务 ${index}`), status: state, displayStatus: state,
  })))
  const snapshot = (limit: number) => {
    const value = projection('main')
    for (const state of states) {
      const group = items.filter((item) => item.displayStatus === state)
      value.tasks[state] = { total: group.length, items: group.slice(0, limit).map((item) => ({ ...item, state })), hasMore: limit < group.length }
    }
    return { projection: value, notModified: false }
  }
  const overview = deferred<api.SpecProjectionResult>()
  const doneResponse = deferred<api.SpecProjectionResult>()
  const pendingResponse = deferred<api.SpecProjectionResult>()
  let shortReads = 0
  let longReads = 0
  vi.mocked(api.getSpecProjection).mockImplementation(async (id, limit = 3) => {
    if (id !== 'main' || limit === 1) return { projection: projection(id), notModified: false }
    if (limit === 3) return ++shortReads === 1 ? snapshot(3) : overview.promise
    const wideRead = ++longReads
    if (wideRead === 1) return doneResponse.promise
    if (wideRead === 2) return pendingResponse.promise
    return snapshot(50)
  })
  vi.mocked(api.listSessionTasks).mockResolvedValue(taskPage(items))

  await openApp()
  fireEvent.click(document.querySelector('.insp-rail [data-tab="tasks"]')!)
  fireEvent.click(inspector().getByRole('button', { name: '按执行状态分组' }))
  const panel = within(inspector().getByRole('region', { name: '按执行状态分组' }))
  const done = within(panel.getByRole('button', { name: /已完成.*3\/4/ }).parentElement!)
  const pending = within(panel.getByRole('button', { name: /未开始.*3\/4/ }).parentElement!)
  act(() => socket('main').onSubscribed?.())
  await advance(300)
  expect(shortReads).toBe(2)
  fireEvent.click(done.getByRole('button', { name: /已完成/ }))
  fireEvent.click(pending.getByRole('button', { name: /未开始/ }))
  expect(longReads).toBe(2)
  await act(async () => { pendingResponse.reject(new Error('未开始组读取失败')); doneResponse.reject(new Error('已完成组读取失败')) })
  expect(pending.getByRole('alert')).toHaveTextContent('未开始组读取失败')
  expect(done.getByRole('alert')).toHaveTextContent('已完成组读取失败')

  await act(async () => { fireEvent.click(done.getByRole('button', { name: '重试' })) })
  expect(done.queryByRole('alert')).toBeNull()
  expect(pending.getByRole('alert')).toHaveTextContent('未开始组读取失败')
  await act(async () => { overview.resolve(snapshot(3)) })
  expect(done.getByRole('button', { name: /已完成.*4\/4/ })).toBeVisible()
  expect(done.getByText('done任务 3')).toBeVisible()
  await act(async () => { fireEvent.click(pending.getByRole('button', { name: '重试' })) })
  expect(pending.queryByRole('alert')).toBeNull()
  expect(pending.getByRole('button', { name: /未开始.*4\/4/ })).toBeVisible()
  expect(longReads).toBe(4)
})

it('离开会话再返回后，旧组的补取响应不能扩宽当前快照', async () => {
  const stale = deferred<api.SpecProjectionResult>()
  const items = Array.from({ length: 4 }, (_, index) => task(`archive-${index}`, `会话账目 ${index}`))
  const view = (sessionId: string, goal: string, limit: number) => {
    const value = { ...projection(sessionId), goal }
    if (sessionId === 'main') value.tasks.done = { total: items.length, items: items.slice(0, limit).map((item) => ({ ...item, state: 'done' })), hasMore: limit < items.length }
    return { projection: value, notModified: false }
  }
  vi.mocked(api.getSpecProjection).mockImplementation(async (id, limit = 3) => {
    if (id === 'main' && limit === 50) return stale.promise
    return view(id, id === 'main' ? '当前主会话目标' : '当前子会话目标', limit)
  })
  vi.mocked(api.listSessionTasks).mockImplementation(async (id) => taskPage(id === 'main' ? items : []))

  await openApp()
  fireEvent.click(document.querySelector('.insp-rail [data-tab="tasks"]')!)
  fireEvent.click(inspector().getByRole('button', { name: '按执行状态分组' }))
  fireEvent.click(inspector().getByRole('button', { name: /已完成.*3\/4/ }))
  expect(api.getSpecProjection).toHaveBeenCalledWith('main', 50)
  await select('child')
  fireEvent.click(document.querySelector('.insp-rail [data-tab="overview"]')!)
  expect(inspector().getByText('当前子会话目标')).toBeVisible()
  await select('main')
  expect(inspector().getByText('当前主会话目标')).toBeVisible()
  await act(async () => { stale.resolve(view('main', '离开前的旧目标', 50)) })
  expect(inspector().getByText('当前主会话目标')).toBeVisible()
  expect(inspector().queryByText('离开前的旧目标')).toBeNull()
  vi.mocked(api.getSpecProjection).mockClear()
  act(() => socket('main').onSubscribed?.())
  await advance(300)
  expect(api.getSpecProjection).toHaveBeenCalledExactlyOnceWith('main', 3)
})

it('祖先批次失败可重试，展开只升级到 100 条，选择任务会切回该批次所属会话', async () => {
  const warnings = vi.spyOn(console, 'error')
  const batchTask = task('t1', '验证凭证', 'main')
  const lastTask = task('t11', '导出最后一批', 'main')
  const batch = [batchTask, ...Array.from({ length: 9 }, (_, i) => task(`peer${i}`, `协办 ${i + 1}`)), lastTask]
  data.messages.main.push({ id: 'batch-message', sessionId: 'main', role: 'agent', text: '批次凭证', at: at + 3, status: 'done', category: 'task', batchId: 'batch-7', taskId: batchTask.id, taskCount: 11 })
  let batchAttempt = 0
  vi.mocked(api.listSessionTasks).mockImplementation(async (id, query) => {
    if (!query?.batchId) return taskPage([])
    expect(id).toBe('main')
    if (++batchAttempt === 1) throw new Error('批次读取失败')
    return taskPage(batch.slice(0, query.limit), { total: batch.length })
  })
  vi.mocked(api.getTaskDetail).mockResolvedValue(taskDetail(lastTask, { steps: [{ id: 'final', seq: 1, title: '编制最终报告', status: 'done', traceCount: 0 }] }))
  await openApp('child')
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: '显示上级会话：主会话' })) })
  const card = within(document.querySelector<HTMLElement>('[data-batch-id="batch-7"]')!)
  expect(card.getByRole('alert')).toHaveTextContent('任务加载失败')
  await act(async () => { fireEvent.click(card.getByRole('button', { name: '重试' })) })
  expect(card.queryByRole('alert')).toBeNull()
  expect(card.getAllByRole('listitem')).toHaveLength(10)
  await act(async () => { fireEvent.click(card.getByRole('button', { name: '还有 1 条' })) })
  expect(card.getAllByRole('listitem')).toHaveLength(11)
  fireEvent.click(card.getByRole('button', { name: '收起' }))
  expect(card.getAllByRole('listitem')).toHaveLength(10)
  fireEvent.click(card.getByRole('button', { name: '展开' }))
  expect(vi.mocked(api.listSessionTasks).mock.calls.filter(([, query]) => query?.batchId)).toEqual([
    ['main', { batchId: 'batch-7', limit: 10 }], ['main', { batchId: 'batch-7', limit: 10 }], ['main', { batchId: 'batch-7', limit: 100 }],
  ])
  await act(async () => { fireEvent.click(card.getByRole('button', { name: '查看任务：导出最后一批' })) })
  expect(row('main')).toHaveAttribute('aria-current', 'page')
  expect(screen.queryByText('子会话消息')).toBeNull()
  expect(api.getTaskDetail).toHaveBeenCalledExactlyOnceWith('main', 't11')
  expect(within(screen.getByRole('dialog', { name: '任务详情' })).getByText('编制最终报告')).toBeVisible()
  expect(warnings.mock.calls.some(args => String(args[0]).includes('same key'))).toBe(false)
})

it('任务确认失败保留卡片，重新确认对账任务和详情，终态撤下写操作', async () => {
  const pending = task('check', '等待复核交易', 'child', { status: 'pending', displayStatus: 'pending', waitingReason: 'confirmation' })
  const completed = { ...pending, status: 'done', displayStatus: 'done' as const, waitingReason: undefined }
  data.messages.child.push({ id: 'task', sessionId: 'child', role: 'agent', text: '核对任务', at: at + 3, status: 'done', category: 'task', taskId: pending.id })
  vi.mocked(api.listSessionTasks).mockResolvedValue(taskPage([pending]))
  vi.mocked(api.getTaskDetail).mockResolvedValue(taskDetail(pending))
  vi.mocked(api.decideTaskConfirmation).mockRejectedValueOnce(new Error('复核接口暂不可用')).mockImplementationOnce(async () => {
    vi.mocked(api.listSessionTasks).mockResolvedValue(taskPage([completed]))
    vi.mocked(api.getTaskDetail).mockResolvedValue(taskDetail(completed))
    return { ok: true }
  })
  await openApp('child')
  const card = within(document.querySelector<HTMLElement>('.msg-task-card')!)
  await act(async () => { fireEvent.click(card.getByRole('button', { name: '查看任务：等待复核交易' })) })
  await act(async () => { fireEvent.click(card.getByRole('button', { name: '确认' })) })
  expect(card.getByRole('alert')).toHaveTextContent('复核接口暂不可用')
  expect(card.getByRole('button', { name: '取消' })).toBeEnabled()
  await act(async () => { fireEvent.click(card.getByRole('button', { name: '确认' })) })
  await advance(300)
  expect(vi.mocked(api.decideTaskConfirmation).mock.calls).toEqual([['child', 'check', 'confirm'], ['child', 'check', 'confirm']])
  expect(api.getTaskDetail).toHaveBeenCalledTimes(2)
  expect(card.queryByRole('alert')).toBeNull()
  expect(card.queryByRole('button', { name: '确认' })).toBeNull()
  expect(card.getByText('已完成')).toBeVisible()
})

it('跟进来源只补指定历史，来源删除与读取错误有反馈，仍可切回所属子会话', async () => {
  const source = { id: 'old-receipt', sessionId: 'main', role: 'user', text: '旧作业的差额说明', at: at - 2, status: 'done' } as const
  const followups = [{ id: 'review', sourceSessionId: 'main', sourceMessageId: source.id, childSessionId: 'child', status: 'active', title: '跨会话复核', summary: '复核差额' }]
  vi.mocked(api.request).mockResolvedValue({ followups })
  vi.mocked(api.getAllSessionMessages).mockRejectedValue(new Error('历史服务中断'))
  await openApp('child')
  const link = () => inspector().getByRole('button', { name: '来源消息' })
  await act(async () => { fireEvent.click(link()) })
  expect(row('main')).toHaveAttribute('aria-current', 'page')
  expect(screen.getByRole('alert')).toHaveTextContent('历史服务中断')
  vi.mocked(api.getAllSessionMessages).mockResolvedValue({ messages: [] })
  await act(async () => { fireEvent.click(link()) })
  expect(screen.getByRole('alert')).toHaveTextContent('来源消息已不可用')
  vi.mocked(api.getAllSessionMessages).mockResolvedValue({ messages: [source, { ...source, id: 'unrelated', text: '无关的旧消息' }] })
  await act(async () => { fireEvent.click(link()) })
  expect(screen.getByText('旧作业的差额说明')).toBeVisible()
  expect(screen.queryByText('无关的旧消息')).toBeNull()
  expect(document.querySelector('[data-timeline-message="old-receipt"]')).toHaveFocus()
  expect(scrollIntoView).toHaveBeenCalledWith({ block: 'center' })
  await act(async () => { fireEvent.click(inspector().getByRole('button', { name: '跟进会话' })) })
  expect(row('child')).toHaveAttribute('aria-current', 'page')
  expect(screen.getByText('子会话消息')).toBeVisible()
  expect(screen.queryByText('旧作业的差额说明')).toBeNull()
})

function metrics(range: '7d' | '30d', messages: number): api.MetricsPayload {
  const totals = {
    turns: messages, messages, tasks: 0, failures: 0,
    ttftP50Ms: null, ttftP90Ms: null, durationP50Ms: null, durationP90Ms: null,
    promptTokens: 0, completionTokens: 0, reasoningTokens: 0, totalTokens: 0,
  }
  return { range, timezone: 'Asia/Shanghai', from: at - 1000, to: at, totals, series: [{ ...totals, date: '2025-10-09', start: at - 1000, end: at }] }
}

it('工作台指标独立重试并忽略旧时间窗响应，从自定义视图返回原会话并填入操作意图', async () => {
  const old = deferred<api.MetricsPayload>()
  let queries30 = 0
  vi.mocked(api.getMetrics).mockImplementation(async (range) => {
    if (range === '7d') return old.promise
    if (++queries30 === 1) throw new Error('30 天指标未生成')
    return metrics('30d', 17)
  })
  await openApp('child')
  const nav = within(screen.getByRole('navigation', { name: '页面' }))
  await act(async () => { fireEvent.click(nav.getByRole('button', { name: '工作台' })) })
  const view = within(screen.getByRole('region', { name: '指标仪表盘' }))
  expect(view.getByText('指标加载中…')).toBeVisible()
  await act(async () => { fireEvent.click(view.getByRole('button', { name: '30天' })) })
  expect(view.getByText('指标暂不可用')).toBeVisible()
  expect(view.getByText('指标服务暂不可用，请稍后重试。')).toBeVisible()
  const statsReads = vi.mocked(api.getStats).mock.calls.length
  await act(async () => { fireEvent.click(view.getByRole('button', { name: '重试' })) })
  const daily = within(view.getByRole('table'))
  expect(daily.getAllByRole('cell', { name: '17' })).toHaveLength(2)
  expect(view.getByRole('button', { name: '30天' })).toHaveClass('active')
  await act(async () => { old.resolve(metrics('7d', 99)) })
  expect(daily.queryByRole('cell', { name: '99' })).toBeNull()
  expect(daily.getAllByRole('cell', { name: '17' })).toHaveLength(2)
  expect(api.getStats).toHaveBeenCalledTimes(statsReads)
  expect(vi.mocked(api.getMetrics).mock.calls).toEqual([['7d'], ['30d'], ['30d']])
  fireEvent.click(screen.getByRole('button', { name: '用对话设计' }))
  expect(row('child')).toHaveAttribute('aria-current', 'page')
  expect(screen.getByText('子会话消息')).toBeVisible()
  expect(screen.getByRole('textbox', { name: '消息输入框' })).toHaveValue('请为当前会话创建一个自定义视图，展示')
  expect(api.sendChat).not.toHaveBeenCalled()
})

it('交付物首取失败可重试，键盘切换到当前会话文件，回到任务交付物可下载并打开来源任务', async () => {
  const file: TaskFile = { id: 'invoice', name: 'invoice.csv', mime: 'text/csv', size: 64, createdAt: at, downloadUrl: '/files/invoice' }
  const source = task('export', '导出发票', 'child')
  const open = vi.spyOn(window, 'open').mockReturnValue(null)
  const result = { groups: [{ taskId: 'export', taskTitle: source.title, taskStatus: 'done', files: [file] }], total: 1, fileCount: 1, hasMore: false }
  vi.mocked(api.getSessionDeliverables).mockResolvedValueOnce(result).mockRejectedValueOnce(new Error('交付物服务不可用')).mockResolvedValue(result)
  vi.mocked(api.getTaskDetail).mockResolvedValue(taskDetail(source, { steps: [{ id: 'receipt', seq: 1, title: '写入发票索引', status: 'done', traceCount: 0 }] }))
  await openApp('child')
  const rail = within(inspector().getByRole('navigation', { name: '右栏导航' }))
  await act(async () => { fireEvent.click(rail.getByRole('button', { name: '交付物' })) })
  expect(inspector().getByRole('alert')).toHaveTextContent('交付物加载失败')
  await act(async () => { fireEvent.click(inspector().getByRole('button', { name: '重试' })) })
  expect(inspector().getByText('共 1 个任务 · 1 个文件')).toBeVisible()
  expect(vi.mocked(api.getSessionDeliverables).mock.calls).toEqual([
    ['child', { limit: 50 }], ['child', { limit: 50 }], ['child', { limit: 50 }],
  ])

  const taskFiles = inspector().getByRole('tab', { name: '任务交付物' })
  const allFiles = inspector().getByRole('tab', { name: '文件' })
  await act(async () => { fireEvent.keyDown(taskFiles, { key: 'End' }) })
  expect(allFiles).toHaveAttribute('aria-selected', 'true')
  expect(allFiles).toHaveFocus()
  expect(listSessionFiles).toHaveBeenCalledWith('child', '', expect.any(AbortSignal))
  await act(async () => { fireEvent.keyDown(allFiles, { key: 'ArrowLeft' }) })
  expect(taskFiles).toHaveAttribute('aria-selected', 'true')
  expect(taskFiles).toHaveFocus()
  fireEvent.click(inspector().getByRole('button', { name: '下载 invoice.csv' }))
  expect(open).toHaveBeenCalledExactlyOnceWith('/files/invoice', '_blank', 'noopener')
  await act(async () => { fireEvent.click(inspector().getByRole('button', { name: '导出发票' })) })
  expect(api.getTaskDetail).toHaveBeenCalledExactlyOnceWith('child', 'export')
  expect(within(screen.getByRole('dialog', { name: '任务详情' })).getByText('写入发票索引')).toBeVisible()
})

it('记忆召回的查询按活动会话隔离，切换会话后弃用尚未返回的旧结果', async () => {
  dialogInJsdom()
  const old = deferred<unknown>()
  let abandoned: AbortSignal | null | undefined
  const recall = { mode: 'hybrid', vectorEnabled: false, items: [{ itemId: 'm', content: '仅当前子会话的发票编号', cite: 'child:m1', score: 0.75 }], paths: [], warnings: [] }
  const mockRequest = async (path: string, options?: RequestInit) => {
    if (path.startsWith('/api/memory/scopes')) return { scopes: [] }
    if (path.startsWith('/api/memory/items')) return { items: [] }
    if (path.startsWith('/api/memory/recall')) {
      if (new URL(path, location.origin).searchParams.get('sessionId') === 'main') {
        abandoned = options?.signal
        return old.promise
      }
      return recall
    }
    return { followups: [] }
  }
  vi.mocked(api.request).mockImplementation(mockRequest as typeof api.request)
  await openApp()
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: '记忆' })) })
  const memory = within(screen.getByRole('dialog', { name: '记忆' }))
  fireEvent.click(memory.getByRole('button', { name: '召回' }))
  fireEvent.change(memory.getByRole('textbox', { name: '召回问题' }), { target: { value: '发票' } })
  await act(async () => { fireEvent.click(memory.getByRole('button', { name: '查询召回' })) })
  expect(memory.getByText('正在读取记忆…')).toBeVisible()
  await act(async () => { fireEvent.click(memory.getByRole('button', { name: '关闭记忆' })) })
  expect(screen.queryByRole('dialog', { name: '记忆' })).toBeNull()
  await select('child')
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: '记忆' })) })
  const childMemory = within(screen.getByRole('dialog', { name: '记忆' }))
  fireEvent.click(childMemory.getByRole('button', { name: '召回' }))
  expect(childMemory.getByRole('textbox', { name: '召回问题' })).toHaveValue('')
  fireEvent.change(childMemory.getByRole('textbox', { name: '召回问题' }), { target: { value: '发票' } })
  await act(async () => { fireEvent.click(childMemory.getByRole('button', { name: '查询召回' })) })
  expect(childMemory.getByText('仅当前子会话的发票编号')).toBeVisible()
  expect(childMemory.getByText('来源 child:m1')).toBeVisible()
  expect(abandoned?.aborted).toBe(true)
  await act(async () => { old.resolve({ ...recall, items: [{ ...recall.items[0], content: '旧会话回执' }] }) })
  expect(childMemory.queryByText('旧会话回执')).toBeNull()
  expect(vi.mocked(api.request).mock.calls.filter(([path]) => path.startsWith('/api/memory/recall')).map(([path]) => new URL(path, location.origin).searchParams.get('sessionId'))).toEqual(['main', 'child'])
})

it('任务分页使用当前游标去重，旧筛选晚到不会复活旧行，读取失败后仍可重试当前筛选', async () => {
  const paid = task('paid', '核对已付发票', 'child')
  const ready = task('ready', '归档付款回执', 'child')
  const failed = task('failed', '补验缺失台账', 'child', { status: 'failed', displayStatus: 'failed' })
  const stale = task('stale', '旧筛选迟到数据', 'child', { status: 'running', displayStatus: 'running' })
  const running = deferred<TaskListPayload>()
  const counts = taskPage([paid, ready, failed, stale]).counts
  let failedReads = 0
  vi.mocked(api.listSessionTasks).mockImplementation(async (id, query) => {
    expect(id).toBe('child')
    if (query?.status === 'running') return running.promise
    if (query?.status === 'failed') {
      if (++failedReads === 1) throw new Error('故障筛选暂不可用')
      return taskPage([failed], { counts })
    }
    if (query?.before === 'page-2') return taskPage([paid, ready], { counts })
    return taskPage([paid], { counts, hasMore: true, nextBefore: 'page-2' })
  })
  await openApp('child')
  const rail = within(inspector().getByRole('navigation', { name: '右栏导航' }))
  fireEvent.click(rail.getByRole('button', { name: /任务/ }))
  const filters = within(inspector().getByRole('group', { name: '任务筛选' }))
  expect(inspector().getByText(paid.title)).toBeVisible()
  await act(async () => { fireEvent.click(inspector().getByRole('button', { name: '加载更多' })) })
  expect(inspector().getAllByText(paid.title)).toHaveLength(1)
  expect(inspector().getByText(ready.title)).toBeVisible()
  expect(inspector().queryByRole('button', { name: '加载更多' })).toBeNull()
  expect(api.listSessionTasks).toHaveBeenLastCalledWith('child', { limit: 50, before: 'page-2', status: undefined })

  fireEvent.click(filters.getByRole('button', { name: /进行中/ }))
  await act(async () => { fireEvent.click(filters.getByRole('button', { name: /失败/ })) })
  expect(inspector().getByRole('alert')).toHaveTextContent('任务加载失败')
  await act(async () => { fireEvent.click(inspector().getByRole('button', { name: '重试' })) })
  expect(inspector().getByText(failed.title)).toBeVisible()
  expect(inspector().queryByText(ready.title)).toBeNull()
  await act(async () => { running.resolve(taskPage([stale], { counts })) })
  expect(filters.getByRole('button', { name: /失败/ })).toHaveAttribute('aria-pressed', 'true')
  expect(inspector().getByText(failed.title)).toBeVisible()
  expect(inspector().queryByText(stale.title)).toBeNull()
  expect(vi.mocked(api.listSessionTasks).mock.calls.filter(([, query]) => query?.status === 'failed')).toEqual([
    ['child', { limit: 50, before: undefined, status: 'failed' }],
    ['child', { limit: 50, before: undefined, status: 'failed' }],
  ])
})

it('任务详情补取更早轨迹时可原游标重试，终态只对账当前会话的任务', async () => {
  const active = task('reconcile', '核对合同', 'child', { mode: 'explore', status: 'running', displayStatus: 'running', progress: 17 })
  const finished: TaskView = { ...active, status: 'done', displayStatus: 'done', progress: 100 }
  data.messages.child.push({ id: 'task-summary', sessionId: 'child', role: 'agent', text: active.title, at: at + 3, status: 'done', category: 'task', taskId: active.id })
  vi.mocked(api.listSessionTasks).mockResolvedValue(taskPage([active]))
  const recent = { seq: 37, category: 'text', at: at + 37, text: '最近一条执行记录' } as const
  const old = { seq: 33, category: 'text', at: at + 33, text: '更早的凭证读取记录' } as const
  let earlierReads = 0
  let settled = false
  vi.mocked(api.getTaskDetail).mockImplementation(async (sessionId, taskId, options) => {
    expect([sessionId, taskId]).toEqual(['child', active.id])
    if (options?.traceBefore) {
      if (++earlierReads === 1) throw new Error('历史轨迹暂不可用')
      return taskDetail(active, { traces: [old, recent], tracesHasMore: false })
    }
    return taskDetail(settled ? finished : active, { traces: [recent], tracesHasMore: true })
  })
  await openApp('child')
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: '查看任务：核对合同' })) })
  const detail = within(screen.getByRole('dialog', { name: '任务详情' }))
  expect(detail.getByText(recent.text)).toBeVisible()
  expect(detail.getByText(/进度 17%/)).toBeVisible()
  await act(async () => { fireEvent.click(detail.getByRole('button', { name: '加载更早轨迹' })) })
  expect(detail.getByRole('alert')).toHaveTextContent('历史轨迹暂不可用')
  expect(detail.getByText(recent.text)).toBeVisible()
  await act(async () => { fireEvent.click(detail.getByRole('button', { name: '加载更早轨迹' })) })
  expect(detail.queryByRole('alert')).toBeNull()
  expect(detail.getByText(old.text)).toBeVisible()
  expect(detail.getAllByText(recent.text)).toHaveLength(1)
  expect(detail.queryByRole('button', { name: '加载更早轨迹' })).toBeNull()
  expect(vi.mocked(api.getTaskDetail).mock.calls.slice(1)).toEqual([
    ['child', active.id, { traceBefore: '37' }], ['child', active.id, { traceBefore: '37' }],
  ])

  vi.mocked(api.getTaskDetail).mockClear()
  const events = socket('child')
  act(() => events.onEvent?.({ type: 'task.updated', id: active.id, eventId: 10, data: { sessionId: 'main', progress: 100, displayStatus: 'done' } }))
  await advance(300)
  expect(api.getTaskDetail).not.toHaveBeenCalled()
  expect(detail.getByText(/进度 17%/)).toBeVisible()
  settled = true
  vi.mocked(api.listSessionTasks).mockResolvedValue(taskPage([finished]))
  act(() => events.onEvent?.({ type: 'task.updated', id: active.id, eventId: 11, data: { sessionId: 'child', progress: 100, status: 'done', displayStatus: 'done' } }))
  expect(detail.getByText(/进度 100%/)).toBeVisible()
  await advance(299)
  expect(api.getTaskDetail).not.toHaveBeenCalled()
  await advance(1)
  expect(api.getTaskDetail).toHaveBeenCalledExactlyOnceWith('child', active.id)
  expect(detail.getByText(old.text)).toBeVisible()
  expect(detail.getAllByText(recent.text)).toHaveLength(1)
})

it('待确认超时随时钟呈现，折叠与子会话入口按当前会话独立保存', async () => {
  const parent = data.tree[0]
  parent.children!.push({ id: 'tax', parentId: 'main', title: '独立税务核验', createdAt: at + 1, archived: 0, pinned: false })
  data.messages.tax = [{ id: 'tax-msg', sessionId: 'tax', role: 'user', text: '这里只读本会话账期', at: at + 2, status: 'done' }]
  localStorage.setItem('simo.insp.overview.main', 'invalid stored preference')
  vi.mocked(api.getSpecProjection).mockImplementation(async (id) => {
    const spec = projection(id)
    spec.goal = id === 'main' ? '主视图的核验目标' : '独立核验目标'
    if (id === 'main') {
      spec.childSessionCount = 2
      spec.childSessionIds = ['child', 'tax']
      spec.pendingConfirmations = { total: 1 }
      spec.oldestPendingPlanAt = at - 12 * 60 * 60 * 1000 + 100
    }
    return { projection: spec, notModified: false }
  })
  await openApp()
  const overview = inspector()
  expect(overview.getByText('主视图的核验目标')).toBeVisible()
  expect(overview.getByText('待确认 1')).toBeVisible()
  const goal = overview.getByRole('button', { name: '目标' })
  fireEvent.click(goal)
  expect(goal).toHaveAttribute('aria-expanded', 'false')
  expect(overview.queryByText('主视图的核验目标')).toBeNull()
  expect(localStorage.getItem('simo.insp.overview.main')).toBe('["goal"]')
  await advance(99)
  expect(overview.queryByText('待确认超时')).toBeNull()
  await advance(1)
  expect(overview.getByText('待确认超时')).toBeVisible()

  const children = overview.getByRole('button', { name: '含 2 个子会话' })
  fireEvent.click(children)
  expect(children).toHaveAttribute('aria-expanded', 'true')
  await act(async () => { fireEvent.click(overview.getByRole('button', { name: /独立税务核验/ })) })
  expect(row('tax')).toHaveAttribute('aria-current', 'page')
  expect(screen.getByText('这里只读本会话账期')).toBeVisible()
  expect(overview.getByText('独立核验目标')).toBeVisible()
  expect(overview.queryByText('待确认超时')).toBeNull()
  expect(screen.queryByText('主会话消息')).toBeNull()

  fireEvent.click(overview.getByRole('button', { name: '收起右栏' }))
  expect(localStorage.getItem('simo.insp.collapsed.tax')).toBe('1')
  await select('main')
  expect(inspector().getByRole('button', { name: '目标' })).toHaveAttribute('aria-expanded', 'false')
  expect(inspector().getByRole('button', { name: '含 2 个子会话' })).toHaveAttribute('aria-expanded', 'false')
  await select('tax')
  expect(screen.getByRole('complementary', { name: '会话右栏' })).toHaveAttribute('data-collapsed', 'true')
})

it('返回底部广播最新本会话消息并持久化，远端较新游标不倒退也不回声', async () => {
  const talks = await import('./tabsync')
  await openApp()
  const incoming = vi.mocked(talks.useTabSync).mock.calls.at(-1)![0]
  const scroller = document.querySelector<HTMLElement>('.conversation-scroll')!
  Object.defineProperties(scroller, { scrollHeight: { value: 1000 }, clientHeight: { value: 200 } })
  scroller.scrollTop = 100
  fireEvent.scroll(scroller)
  vi.mocked(talks.publishTabSync).mockClear()
  vi.mocked(api.markSessionRead).mockClear()
  const newer = { id: 'newer', sessionId: 'main', role: 'agent' as const, text: '可见新回执', at: at + 700, status: 'done' as const }
  await act(async () => { socket('main').onMessageCreated?.(newer) })
  expect(talks.publishTabSync).not.toHaveBeenCalled()
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: /回到底部/ })) })
  const reads = () => vi.mocked(talks.publishTabSync).mock.calls.map(([message]) => message).filter((message) => message.type === 'read_cursor_changed')
  expect(reads()).toEqual([expect.objectContaining({ sessionId: 'main', at: newer.at })])
  expect(api.markSessionRead).toHaveBeenCalledExactlyOnceWith('main')
  act(() => {
    incoming({ type: 'read_cursor_changed', sessionId: 'main', at: at + 900, opId: 'legacy-peer-read' })
    incoming({ type: 'read_cursor_changed', sessionId: 'main', at: at + 750, tabId: 'peer', opId: 'older-peer-read' })
  })
  await act(async () => { socket('main').onMessageCreated?.({ ...newer, id: 'after', at: at + 800 }) })
  expect(reads()).toHaveLength(1)
  await act(async () => { socket('main').onMessageCreated?.({ ...newer, id: 'newest', at: at + 1000 }) })
  expect(reads().map((message) => message.at)).toEqual([at + 700, at + 1000])
})

it('详情恢复失败时保留原暂停步骤并提示原因，重试成功后清除错误并显示实际步骤', async () => {
  const waiting = task('resume', '核对月末台账', 'main', { status: 'running', displayStatus: 'running', waitingReason: 'resource', progress: 25 })
  const step = { id: 'resume-step', seq: 2, title: '核对原单', status: 'running', traceCount: 0 }
  vi.mocked(api.listSessionTasks).mockResolvedValue(taskPage([waiting]))
  vi.mocked(api.getTaskDetail).mockResolvedValue(taskDetail(waiting, { steps: [step] }))
  vi.mocked(api.resumeTask).mockRejectedValueOnce(new Error('服务暂不能恢复')).mockResolvedValue({ resumedStepId: step.id })
  await openApp()
  await act(async () => { fireEvent.click(inspector().getByRole('button', { name: /任务，1 个进行中/ })) })
  await act(async () => { fireEvent.click(inspector().getByRole('button', { name: /^核对月末台账/ })) })
  const dialog = within(screen.getByRole('dialog', { name: '任务详情' }))
  const resume = () => dialog.getByRole('button', { name: '恢复任务' })
  await act(async () => { fireEvent.click(resume()) })
  expect(dialog.getByRole('alert')).toHaveTextContent('服务暂不能恢复')
  expect(dialog.getByText(/恢复后从第 2 步「核对原单」继续/)).toBeVisible()
  expect(resume()).toBeEnabled()
  await act(async () => { fireEvent.click(resume()) })
  expect(dialog.queryByRole('alert')).toBeNull()
  expect(dialog.getByText('已从第 2 步「核对原单」继续')).toBeVisible()
  expect(vi.mocked(api.resumeTask).mock.calls.map(([owner, id]) => [owner, id])).toEqual([['main', 'resume'], ['main', 'resume']])
})

it('任务与交付物待取或读取失败显示未知，确认读取为空才显示真实零', async () => {
  const first = deferred<TaskListPayload>()
  const files = deferred<Awaited<ReturnType<typeof api.getSessionDeliverables>>>()
  const value = projection('main')
  value.taskItems = []
  vi.mocked(api.getSpecProjection).mockResolvedValue({ projection: value, notModified: false })
  vi.mocked(api.listSessionTasks).mockReturnValueOnce(first.promise)
  vi.mocked(api.getSessionDeliverables).mockReturnValueOnce(files.promise)
  await openApp()
  const footer = () => document.querySelector('.insp-foot')!
  expect(footer()).toHaveTextContent('任务 — · 交付物 —')
  expect(inspector().queryByText('本会话还没有任务。')).toBeNull()
  await act(async () => { first.reject(new Error('首取任务暂不可用')); files.resolve({ groups: [], total: 0, fileCount: 0, hasMore: false }) })
  expect(footer()).toHaveTextContent('任务 — · 交付物 0')
  await advance(4000)
  expect(footer()).toHaveTextContent('任务 0 · 交付物 0')
  expect(inspector().getByText('本会话还没有任务。')).toBeVisible()
  expect(inspector().getByRole('button', { name: '任务，0 个进行中' })).toHaveAttribute('aria-disabled', 'true')
})

it('实时在线漏帧时四秒补取进度，单次请求在途去重且较新的实时结果胜过旧快照', async () => {
  const running = task('timed', '逐项对账', 'main', { status: 'running', displayStatus: 'running', progress: 10, updatedAt: at })
  const responses = [deferred<TaskListPayload>(), deferred<TaskListPayload>()]
  const polls: AbortSignal[] = []
  vi.mocked(api.listSessionTasks).mockImplementation(async (_id, _query, signal) => {
    if (!signal) return taskPage([running])
    polls.push(signal)
    return responses[polls.length - 1].promise
  })
  await openApp()
  await act(async () => { fireEvent.click(inspector().getByRole('button', { name: /任务，1 个进行中/ })) })
  const card = () => inspector().getByRole('button', { name: /^逐项对账/ })
  expect(card()).toHaveTextContent('10%')
  const source = socket('main')
  act(() => source.onStatus('open'))
  await advance(3999)
  expect(polls).toHaveLength(0)
  await advance(1)
  expect(polls).toHaveLength(1)
  await advance(4000)
  expect(polls).toHaveLength(1)
  await act(async () => { responses[0].resolve(taskPage([{ ...running, updatedAt: at + 1, progress: 40 }, { ...running, updatedAt: at + 1, progress: 40 }])) })
  expect(card()).toHaveTextContent('40%')
  expect(inspector().getAllByRole('button', { name: /^逐项对账/ })).toHaveLength(1)
  await advance(4000)
  expect(polls).toHaveLength(2)
  await act(async () => {
    source.onEvent?.({ type: 'task.progress', id: 'timed', eventId: 81, data: { sessionId: 'main', progress: 55, updatedAtMs: at + 3 } })
    source.onEvent?.({ type: 'task.progress', id: 'timed', eventId: 81, data: { sessionId: 'main', progress: 99, updatedAtMs: at + 3 } })
    responses[1].resolve(taskPage([{ ...running, updatedAt: at + 2, progress: 45 }]))
  })
  expect(card()).toHaveTextContent('55%')
})

it('兜底任务读取失败保留可见值，切换会话取消在途读取并忽略迟到结果', async () => {
  const running = task('old', '旧会话计算', 'main', { status: 'running', displayStatus: 'running', progress: 10 })
  const fresh = task('new', '当前核对', 'child', { status: 'running', displayStatus: 'running', progress: 20 })
  const held = deferred<TaskListPayload>()
  let attempts = 0
  let childPolls = 0
  let pendingSignal: AbortSignal | undefined
  vi.mocked(api.listSessionTasks).mockImplementation(async (id, _query, signal) => {
    if (id === 'child') { if (signal) childPolls++; return taskPage([fresh]) }
    if (!signal) return taskPage([running])
    if (++attempts === 1) throw new Error('后台网络断开')
    pendingSignal = signal
    return held.promise
  })
  await openApp()
  await act(async () => { fireEvent.click(inspector().getByRole('button', { name: /任务，1 个进行中/ })) })
  await advance(4000)
  expect(inspector().getByRole('button', { name: /^旧会话计算/ })).toHaveTextContent('10%')
  expect(inspector().queryByRole('alert')).toBeNull()
  await advance(4000)
  expect(pendingSignal?.aborted).toBe(false)
  await select('child')
  expect(pendingSignal?.aborted).toBe(true)
  await act(async () => { held.resolve(taskPage([{ ...running, progress: 99 }])) })
  expect(inspector().queryByRole('button', { name: /^旧会话计算/ })).toBeNull()
  expect(inspector().getByRole('button', { name: /^当前核对/ })).toHaveTextContent('20%')
  await advance(4001)
  expect(attempts).toBe(2)
  expect(childPolls).toBe(1)
})


it('投影、任务和交付物三源均失败时右栏保持未知，不生成空态或零计数', async () => {
  vi.mocked(api.getSpecProjection).mockRejectedValue(new Error('投影暂不可用'))
  vi.mocked(api.listSessionTasks).mockRejectedValue(new Error('任务暂不可用'))
  vi.mocked(api.getSessionDeliverables).mockRejectedValue(new Error('交付物暂不可用'))
  await openApp()
  expect(inspector().getByRole('alert')).toHaveTextContent('投影暂不可用')
  expect(document.querySelector('.insp-foot')).toHaveTextContent('任务 — · 交付物 —')
  expect(inspector().queryByText(/本会话还没有任务|暂无交付物|0 个进行中/)).toBeNull()
  fireEvent.click(inspector().getByRole('button', { name: '任务' }))
  expect(inspector().getByRole('alert')).toHaveTextContent('任务加载失败')
  expect(inspector().queryByText(/^全部 0$/)).toBeNull()
})
