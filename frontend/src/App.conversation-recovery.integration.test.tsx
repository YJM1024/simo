import { BroadcastChannel as NativeChannel } from 'node:worker_threads'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { beforeEach, expect, it, vi } from 'vitest'
import App from './app'
import { at, MockWebSocket, projection, createSnapshot } from './App.test-utils'
import { installAppIntegration, editor, frame, launch, right, row, scoped, sidebar, wire } from './App.integration.test-utils'
import type { TaskView } from './types'

const { server, useSnapshot } = installAppIntegration()
let snapshot: ReturnType<typeof createSnapshot>
let tasks: TaskView[]

beforeEach(() => {
  snapshot = createSnapshot()
  tasks = []
  useSnapshot(snapshot, () => tasks)
})

it('真树旧快照尚未送达时，后台帧即时显示目标会话未读点且后续同步已读', async () => {
  const first = { at: at + 20, order: 3 }
  const next = { ...first, order: 4 }
  let shouldHold = false
  let treeBlocked = false
  let deliverOldTree!: () => void
  const oldTreeReady = new Promise<void>(resolve => { deliverOldTree = resolve })
  server.use(
    http.get('/api/sessions/tree', async () => {
      if (shouldHold && !treeBlocked) {
        treeBlocked = true
        const oldTree = structuredClone(snapshot.tree)
        oldTree[0].title = '已收到旧快照的主会话'
        await oldTreeReady
        return HttpResponse.json({ tree: oldTree })
      }
      return HttpResponse.json({ tree: snapshot.tree })
    }),
    http.post(`${scoped}/read`, ({params}) => {
      if (params.owner === 'child') {
        snapshot.tree[0].children![0].hasUnread = false
        return HttpResponse.json({ hasUnread: false, position: first })
      }
      return new HttpResponse(null, { status: 204 })
    }),
  )
  await launch()
  shouldHold = true
  fireEvent.click(sidebar().getByRole('button', { name: '刷新会话' }))
  try {
    await waitFor(() => expect(treeBlocked).toBe(true))
    snapshot.tree[0].children![0].hasUnread = true
    frame('session_unread', { sessionId: 'child', position: first })
    expect(within(row('child')).getByLabelText('未读')).toBeVisible()
    expect(within(row('main')).queryByLabelText('未读')).toBeNull()
  } finally {
    deliverOldTree()
  }
  await sidebar().findByText('已收到旧快照的主会话')
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
  fireEvent.click(row('child'))
  await waitFor(() => expect(within(row('child')).queryByLabelText('未读')).toBeNull())
  fireEvent.click(row('main'))
  await waitFor(() => expect(row('main')).toHaveAttribute('aria-current', 'page'))
  frame('session_unread', { sessionId: 'child', position: first })
  expect(within(row('child')).queryByLabelText('未读')).toBeNull()
  snapshot.tree[0].children![0].hasUnread = true
  frame('session_unread', { sessionId: 'child', position: next })
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
  frame('session_read', { sessionId: 'child', position: first })
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
  snapshot.tree[0].children![0].hasUnread = false
  frame('session_read', { sessionId: 'child', position: next })
  expect(within(row('child')).queryByLabelText('未读')).toBeNull()
  expect(row('main')).toHaveAttribute('aria-current', 'page')
})

it('旧会话树不能覆盖本页新草稿的选中态、输入和首条消息', async () => {
  const id = 'held-tree-draft'
  const message = '草稿在会话树同步后仍提交到原会话'
  let hold = false
  let treeBlocked = false
  let releaseTree!: () => void
  const olderResponse = new Promise<void>(resolve => { releaseTree = resolve })
  const posted: string[] = []
  server.use(
    http.get('/api/sessions/tree', async () => {
      if (hold && !treeBlocked) {
        treeBlocked = true
        const olderTree = [{ ...snapshot.tree[0], title: '同步完成的主会话' }]
        await olderResponse
        return HttpResponse.json({ tree: olderTree })
      }
      return HttpResponse.json({ tree: snapshot.tree })
    }),
    http.post('/api/sessions', async ({ request }) => {
      const body = await request.json() as { parentId: string }
      expect(body.parentId).toBe('main')
      posted.push(id)
      return HttpResponse.json({ draft: true, session: { id, title: '新会话', parentId: 'main' } }, { status: 201 })
    }),
    http.post('/api/chat', async ({ request }) => {
      const body = await request.json() as { sessionId: string; text: string }
      expect(body).toMatchObject({ sessionId: id, text: message })
      snapshot.tree[0].children!.push({ id, title: '持久新会话', parentId: 'main', createdAt: at + 1, archived: 0, pinned: false })
      snapshot.messages[id] = [{ id: 'first-held-tree-message', sessionId: id, role: 'user', text: body.text, at: at + 8, status: 'done' }]
      return HttpResponse.json({ messageId: 'first-held-tree-message' }, { status: 202 })
    }),
  )
  const app = await launch()
  hold = true
  fireEvent.click(sidebar().getByRole('button', { name: '刷新会话' }))
  try {
    await waitFor(() => expect(treeBlocked).toBe(true))
    fireEvent.click(sidebar().getAllByRole('button', { name: '新建会话' })[0])
    await waitFor(() => expect(row(id)).toHaveAttribute('aria-current', 'page'))
    fireEvent.change(editor(), { target: { value: message } })
    expect(within(row(id)).queryByRole('button', { name: '会话操作' })).toBeNull()
    expect(posted).toEqual([id])
  } finally {
    releaseTree()
  }
  await sidebar().findByText('同步完成的主会话')
  expect(row(id)).toHaveAttribute('aria-current', 'page')
  expect(editor()).toHaveValue(message)
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  await screen.findByText(message)
  fireEvent.click(sidebar().getByRole('button', { name: '刷新会话' }))
  expect(await sidebar().findByText('持久新会话')).toBeVisible()
  expect(row(id)).toHaveAttribute('data-depth', '1')
  expect(row(id)).toHaveAttribute('aria-current', 'page')
  expect(document.querySelectorAll(`.session-row[data-session-id="${id}"]`)).toHaveLength(1)

  app.unmount()
  render(<App />)
  await screen.findByText(message)
  expect(row(id)).toHaveAttribute('aria-current', 'page')

  snapshot.tree[0].children = snapshot.tree[0].children!.filter(session => session.id !== id)
  fireEvent.click(sidebar().getByRole('button', { name: '刷新会话' }))
  await waitFor(() => expect(row('main')).toHaveAttribute('aria-current', 'page'))
  expect(row(id)).toBeNull()
})

it('从新会话草稿发送首条带附件消息，失去上传响应可重试，服务端物化后菜单与投影接管', async () => {
  const writes: Array<{ path: string; body: Record<string, unknown> }> = []
  const uploaded: string[] = []
  const projections: string[] = []
  let rejectUpload = true
  server.use(
    http.post('/api/sessions', async ({ request }) => {
      writes.push({ path: 'draft', body: await request.json() as Record<string, unknown> })
      return HttpResponse.json({ session: { id: 'receipt', title: '新会话' } })
    }),
    http.post('/api/chat', async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      writes.push({ path: 'chat', body })
      snapshot.tree[0].children?.push({ id: 'receipt', title: '新会话', parentId: 'main', createdAt: at + 1, archived: 0, pinned: false })
      snapshot.messages.receipt = [{
        id: 'known-receipt', sessionId: 'receipt', role: 'user', text: String(body.text), at: at + 8, status: 'done',
        attachments: [{ id: 'upload-receipt', name: 'invoice.txt' }],
      }]
      return HttpResponse.json({ messageId: 'known-receipt' })
    }),
    http.get(`${scoped}/spec-projection`, ({ params }) => {
      const id = String(params.owner)
      projections.push(id)
      return HttpResponse.json(projection(id))
    }),
  )
  const fetchThroughMSW = globalThis.fetch
  vi.spyOn(globalThis, 'fetch').mockImplementation((input, init) => {
    if (typeof input !== 'string' || !input.startsWith('/api/uploads?')) return fetchThroughMSW(input, init)
    expect(input).toBe('/api/uploads?sessionId=receipt')
    const file = (init?.body as FormData).get('file') as File
    uploaded.push(file.name)
    return Promise.resolve(rejectUpload
      ? HttpResponse.json({ error: 'fixture upload unavailable' }, { status: 503 })
      : HttpResponse.json({ attachments: [{ id: 'upload-receipt', name: file.name, mime: 'text/plain' }] }))
  })
  await launch()
  fireEvent.click(sidebar().getAllByRole('button', { name: '新建会话' })[0])
  await waitFor(() => expect(row('receipt')).toHaveAttribute('aria-current', 'page'))
  expect(writes).toEqual([{path: 'draft', body: {parentId: 'main', title: '新会话'}}])
  expect(within(row('receipt')).queryByRole('button', { name: '会话操作' })).toBeNull()
  expect(projections).not.toContain('receipt')

  const input = document.querySelector<HTMLInputElement>('.composer input[type="file"]')!
  const file = new File(['invoice'], 'invoice.txt', { type: 'text/plain' })
  fireEvent.change(input, { target: { files: [file] } })
  await waitFor(() => expect(uploaded).toEqual(['invoice.txt']))
  await screen.findByText('fixture upload unavailable')
  expect(screen.queryByLabelText('待发送附件')).toBeNull()
  rejectUpload = false
  fireEvent.change(input, { target: { files: [file] } })
  expect(await screen.findByLabelText('待发送附件')).toHaveTextContent('invoice.txt')
  fireEvent.click(screen.getByRole('button', { name: '移除 invoice.txt' }))
  expect(screen.queryByLabelText('待发送附件')).toBeNull()
  fireEvent.change(input, { target: { files: [file] } })
  await screen.findByLabelText('待发送附件')
  fireEvent.change(editor(), { target: { value: '请从附件核对付款凭证' } })
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  expect(await screen.findByText('请从附件核对付款凭证')).toBeVisible()
  expect(screen.getByRole('link', { name: 'invoice.txt' })).toHaveAttribute('href', '/api/uploads/upload-receipt')
  expect(writes[1]).toEqual({ path: 'chat', body: {
    sessionId: 'receipt', text: '请从附件核对付款凭证', attachments: ['upload-receipt'], clientMutationId: expect.any(String),
  } })
  expect(within(row('receipt')).getByRole('button', { name: '会话操作' })).toBeEnabled()
  await waitFor(() => expect(projections).toContain('receipt'))
})

it('停止动作按两条活动回复分别发送，断线重连使用确定的日志游标并接回新消息', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  try {
    render(<App />)
    await vi.waitFor(() => expect(screen.getByText('主会话消息')).toBeVisible())
    const first = wire()
    frame('reply.delta', { id: 'stream-1', sessionId: 'main', delta: '会终止的第一段' }, 31)
    frame('reply.delta', { id: 'stream-2', sessionId: 'main', delta: '会终止的第二段' }, 32)
    expect(await vi.waitFor(() => screen.getByText('会终止的第二段'))).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: '停止' }))
    await vi.waitFor(() => expect(first.sent.map(raw => JSON.parse(raw)).filter(item => item.type === 'correct')).toEqual([
      { type: 'correct', data: { messageId: 'stream-1', sessionId: 'main' } },
      { type: 'correct', data: { messageId: 'stream-2', sessionId: 'main' } },
    ]))
    frame('reply.delta', { id: 'stream-1', sessionId: 'main', delta: '被撤回的迟到内容' }, 33)
    expect(screen.queryByText(/被撤回的迟到内容/)).toBeNull()
    act(() => first.emit('close', {}))
    await vi.waitFor(() => expect(screen.getAllByText(/重连/).length).toBeGreaterThan(0))
    await act(async () => { await vi.advanceTimersByTimeAsync(800) })
    expect(wire()).not.toBe(first)
    await vi.waitFor(() => expect(wire().sent.map(raw => JSON.parse(raw))).toContainEqual({ type: 'subscribe', data: { sessionId: 'main', since: 33, ack: true } }))
    frame('error', { message: '服务端拒绝了订阅' })
    await vi.waitFor(() => expect(screen.getByText(/服务端拒绝了订阅/)).toBeVisible())
    frame('message.created', { id: 'recovered', sessionId: 'main', role: 'agent', text: '重连后恢复可读记录', status: 'done', at: at + 90 }, 34)
    await vi.waitFor(() => expect(screen.getByText('重连后恢复可读记录')).toBeVisible())
  } finally {
    vi.useRealTimers()
  }
})

it('从失败回复把本会话最近输入填回编辑器，明确确认前不会新增消息，并通过剪贴板回读助手正文', async () => {
  snapshot.messages.main.push(
    { id: 'question', sessionId: 'main', role: 'user', text: '再核对财务数据', status: 'done', at: at + 3 },
    { id: 'failure', sessionId: 'main', role: 'agent', text: '', status: 'error', at: at + 4 },
    { id: 'next', sessionId: 'main', role: 'agent', text: '已完成上笔核对', status: 'done', at: at + 5 },
  )
  const clipboard = vi.fn().mockRejectedValue(new Error('此页面无剪贴板写权限'))
  const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
  const originalCommand = Object.getOwnPropertyDescriptor(document, 'execCommand')
  let copied = ''
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: clipboard } })
  Object.defineProperty(document, 'execCommand', { configurable: true, value: (kind: string) => {
    expect(kind).toBe('copy')
    copied = Array.from(document.querySelectorAll('textarea')).at(-1)?.value ?? ''
    return copied.length > 0
  } })
  try {
    await launch()
    expect(screen.getByText('回复生成失败，未返回内容。')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: '重试' }))
    expect(editor()).toHaveValue('再核对财务数据')
    expect(editor()).toHaveFocus()
    expect(snapshot.chatBodies).toEqual([])
    const reply = screen.getByText('已完成上笔核对').closest('article')!
    const copy = within(reply).getByRole('button', { name: '复制消息' })
    fireEvent.click(copy)
    await waitFor(() => expect(copy).toHaveTextContent('已复制'))
    expect(copied).toBe('已完成上笔核对')
    expect(clipboard).toHaveBeenCalledWith(copied)
    expect(editor()).toHaveFocus()
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() => expect(snapshot.chatBodies).toMatchObject([{ sessionId: 'main', text: '再核对财务数据' }]))
    expect(await screen.findAllByText('再核对财务数据')).toHaveLength(2)
  } finally {
    if (originalClipboard) Object.defineProperty(navigator, 'clipboard', originalClipboard)
    else Reflect.deleteProperty(navigator, 'clipboard')
    if (originalCommand) Object.defineProperty(document, 'execCommand', originalCommand)
    else Reflect.deleteProperty(document, 'execCommand')
  }
})

it('侧栏键盘选择与重命名贯通会话树，失败保留编辑稿，成功失效旧 ETag', async () => {
  const findTree = vi.fn()
  const renames: Array<{owner: string; title: string}> = []
  let refuseRename = true
  let currentTag = '"sessions-old"'
  server.use(
    http.get('/api/sessions/tree', ({ request }) => {
      const previous = request.headers.get('if-none-match')
      findTree(previous)
      if (previous === currentTag) return new HttpResponse(null, { status: 304, headers: {ETag: currentTag} })
      return HttpResponse.json({tree: snapshot.tree}, {headers: {ETag: currentTag}})
    }),
    http.patch(`${scoped}`, async ({ params, request }) => {
      const {title} = await request.json() as {title: string}
      renames.push({owner: String(params.owner), title})
      if (refuseRename) return HttpResponse.json({error: 'temporary error'}, {status: 503})
      snapshot.tree[0].children![0].title = title
      currentTag = '"sessions-updated"'
      return new HttpResponse(null, {status: 204})
    }),
  )
  await launch()
  fireEvent.keyDown(row('child'), {key: 'Enter'})
  await screen.findByText('子会话消息')
  fireEvent.click(sidebar().getByRole('button', {name: '折叠 子会话: 子会话'}))
  expect(row('grand')).toBeNull()
  expect(row('child')).toHaveAttribute('aria-current', 'page')
  fireEvent.click(sidebar().getByRole('button', {name: '展开 子会话: 子会话'}))
  expect(row('grand')).toHaveTextContent('孙会话')

  fireEvent.click(sidebar().getByRole('button', {name: '刷新会话'}))
  await waitFor(() => expect(findTree).toHaveBeenLastCalledWith('"sessions-old"'))
  expect(row('child')).toHaveAttribute('aria-current', 'page')
  fireEvent.doubleClick(within(row('child')).getByText('子会话'))
  const name = sidebar().getByRole('textbox', {name: '重命名会话'})
  expect(name).toHaveFocus()
  fireEvent.change(name, {target: {value: '  账本审计  '}})
  fireEvent.keyDown(name, {key: 'Enter'})
  expect(await screen.findByText(/请求失败（503）/)).toBeVisible()
  expect(name).toHaveValue('  账本审计  ')
  refuseRename = false
  fireEvent.keyDown(name, {key: 'Enter'})
  expect(await within(row('child')).findByText('账本审计')).toBeVisible()
  expect(renames).toEqual(Array(2).fill({owner: 'child', title: '账本审计'}))
  expect(findTree).toHaveBeenLastCalledWith(null)
  expect(row('child')).toHaveAttribute('aria-current', 'page')
  expect(screen.getByText('子会话消息')).toBeVisible()
})

it('新会话物化后同步到真实父节点，原地编辑的标题仍可用一次回车持久保存', async () => {
  const user = userEvent.setup()
  const id = 'new-workbench-session'
  const title = '工作台核验'
  server.use(
    http.post('/api/sessions', () => HttpResponse.json({ session: { id, title: '新会话' } }, { status: 201 })),
    http.post('/api/chat', async ({ request }) => {
      const body = await request.json() as { sessionId: string; text: string }
      expect(body.sessionId).toBe(id)
      snapshot.tree[0].children!.push({ id, title: '新会话', parentId: 'main', createdAt: at + 1, archived: 0, pinned: false })
      snapshot.messages[id] = [{ id: 'first-message', sessionId: id, role: 'user', text: body.text, at: at + 8, status: 'done' }]
      return HttpResponse.json({ messageId: 'first-message' }, { status: 202 })
    }),
  )
  await launch()
  fireEvent.click(sidebar().getAllByRole('button', { name: '新建会话' })[0])
  await waitFor(() => expect(row(id)).toHaveAttribute('aria-current', 'page'))
  fireEvent.change(editor(), { target: { value: '工作台核验首条消息' } })
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  await screen.findByText('工作台核验首条消息')
  expect(row(id)).toHaveAttribute('data-depth', '0')
  await within(row(id)).findByRole('button', { name: '会话操作' })

  fireEvent.doubleClick(within(row(id)).getByText('新会话'))
  const originalEditor = within(row(id)).getByRole<HTMLInputElement>('textbox', { name: '重命名会话' })
  fireEvent.change(originalEditor, { target: { value: title } })
  await user.keyboard('{Control>}a{/Control}')
  expect(originalEditor.selectionStart).toBe(0)
  expect(originalEditor.selectionEnd).toBe(title.length)
  frame('session_read', { sessionId: id })
  await waitFor(() => expect(row(id)).toHaveAttribute('data-depth', '1'))
  expect(originalEditor).not.toBeInTheDocument()
  const currentEditor = within(row(id)).getByRole('textbox', { name: '重命名会话' })
  expect(currentEditor).toHaveValue(title)
  expect(currentEditor).toHaveFocus()

  const replacement = 'Workbench verified'
  await user.keyboard(replacement)
  await user.keyboard('{Enter}')
  expect(await within(row(id)).findByText(replacement)).toBeVisible()
  expect(snapshot.renameBodies).toEqual([{ id, title: replacement }])
  expect(row(id)).toHaveAttribute('aria-current', 'page')

  await user.dblClick(within(row(id)).getByText(replacement))
  fireEvent.change(within(row(id)).getByRole('textbox', { name: '重命名会话' }), { target: { value: '取消编辑' } })
  await user.keyboard('{Escape}')
  expect(within(row(id)).getByText(replacement)).toBeVisible()
  expect(snapshot.renameBodies).toEqual([{ id, title: replacement }])

  await user.dblClick(within(row(id)).getByText(replacement))
  const blurTitle = '工作台复核'
  fireEvent.change(within(row(id)).getByRole('textbox', { name: '重命名会话' }), { target: { value: blurTitle } })
  await user.click(within(row('main')).getByText('主会话', { exact: true }))
  expect(await within(row(id)).findByText(blurTitle)).toBeVisible()
  expect(row('main')).toHaveAttribute('aria-current', 'page')
  expect(snapshot.renameBodies).toEqual([{ id, title: replacement }, { id, title: blurTitle }])
})

it('后台未读帧合并刷新树和统计，统计失败保留旧计数并在下一窗口恢复', async () => {
  const statReads: string[] = []
  let statsShouldFail = false
  let messageCount = 10
  const silentWarning = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
  server.use(http.get('/api/stats', ({request}) => {
    statReads.push(new URL(request.url).searchParams.get('metric') ?? '')
    if (statsShouldFail) return HttpResponse.json({error: 'offline'}, {status: 503})
    return HttpResponse.json({totals: {tokens: 15420, messages: messageCount, tasks: 0}})
  }))
  vi.useFakeTimers({toFake: ['setTimeout', 'clearTimeout']})
  try {
    render(<App />)
    await vi.waitFor(() => expect(sidebar().getByText(/10 条消息/)).toBeVisible())
    statsShouldFail = true
    snapshot.tree[0].children![0].hasUnread = true
    const before = snapshot.listCalls
    frame('session_unread', {sessionId: 'child'})
    frame('session_unread', {sessionId: 'child'})
    await vi.waitFor(() => expect(statReads).toEqual(['messages', 'messages']))
    await act(async () => { await vi.advanceTimersByTimeAsync(300) })
    await vi.waitFor(() => expect(within(row('child')).getByLabelText('未读')).toBeVisible())
    expect(snapshot.listCalls).toBe(before + 1)
    expect(sidebar().getByText(/10 条消息/)).toBeVisible()
    expect(silentWarning).toHaveBeenCalledWith('全局统计刷新失败，保留旧值', expect.any(Error))
    await act(async () => { await vi.advanceTimersByTimeAsync(701) })
    statsShouldFail = false
    messageCount = 11
    frame('session_unread', {sessionId: 'child'})
    await vi.waitFor(() => expect(sidebar().getByText(/11 条消息/)).toBeVisible())
    expect(statReads).toEqual(['messages', 'messages', 'messages'])
    expect(row('main')).toHaveAttribute('aria-current', 'page')
  } finally {
    vi.useRealTimers()
  }
})

it('正文 Markdown 保持组合标记与内联代码边界，链接不允许透过普通聊天正文执行脚本', async () => {
  const content = [
    '读取 [票据索引](https://example.test/a_(b)) 和 [邮件](mailto:finance@example.test)。',
    '保留 [无效](javascript:void(0)) 与 [没有闭合](https://example.test/(。单独的反引号 `。',
    '**加粗 `a*b` 仍加粗**、~~旧金额~~、*斜体*、_强调_ 与 snake_case_identifier。',
    '普通 ** 开头，~~ 后带空格，未关闭 _强调 和 *斜体。',
  ].join('\n\n')
  snapshot.messages.main.push({id: 'md-record', sessionId: 'main', role: 'agent', text: content, at: at + 1, status: 'done'})
  await launch()
  const body = document.querySelector<HTMLElement>('article[data-message-id="md-record"] .msg-text')!
  const messages = within(body)
  expect(messages.getByRole('link', {name: '票据索引'})).toHaveAttribute('href', 'https://example.test/a_(b)')
  expect(messages.getByRole('link', {name: '邮件'})).toHaveAttribute('href', 'mailto:finance@example.test')
  expect(messages.queryByRole('link', {name: '无效'})).toBeNull()
  expect(body).toHaveTextContent('[无效](javascript:void(0))')
  expect(body).toHaveTextContent('[没有闭合](https://example.test/(。单独的反引号 `。')
  expect(body.querySelector('strong code')).toHaveTextContent('a*b')
  expect(body.querySelector('del')).toHaveTextContent('旧金额')
  expect(Array.from(body.querySelectorAll('em')).map(element => element.textContent)).toEqual(['斜体', '强调'])
  expect(body).toHaveTextContent('snake_case_identifier')
  expect(body).toHaveTextContent('普通 ** 开头，~~ 后带空格，未关闭 _强调 和 *斜体。')
})

it('组合输入不会误发送，跨标签切换快捷键保留并按新键发送当前会话', async () => {
  localStorage.setItem('simo.composer.send-mode', 'enter-newline')
  const peer = new NativeChannel('simo.composer.sendMode.v1')
  const received: unknown[] = []
  peer.addEventListener('message', event => {received.push(event.data)})
  vi.stubGlobal('BroadcastChannel', NativeChannel)
  vi.useFakeTimers({toFake: ['Date']})
  try {
    const app = await launch()
    const input = editor()
    expect(screen.getByText('Enter 换行，Shift+Enter 发送')).toBeVisible()
    expect(localStorage.getItem('simo.composer.send-mode')).toBeNull()
    expect(localStorage.getItem('simo.composer.sendMode')).toBe('shift-enter')
    fireEvent.change(input, {target: {value: '滚动核对原始凭证'}})
    fireEvent.compositionStart(input)
    fireEvent.keyDown(input, {key: 'Enter', shiftKey: true})
    fireEvent.compositionEnd(input)
    fireEvent.keyDown(input, {key: 'Enter', shiftKey: true})
    expect(snapshot.chatBodies).toHaveLength(0)
    expect(input).toHaveValue('滚动核对原始凭证')
    vi.setSystemTime(Date.now() + 80)
    fireEvent.keyDown(input, {key: 'Enter'})
    expect(snapshot.chatBodies).toHaveLength(0)
    fireEvent.click(screen.getByRole('button', {name: /切换发送方式/}))
    await waitFor(() => expect(received).toEqual(['enter']))
    expect(localStorage.getItem('simo.composer.sendMode')).toBe('enter')
    peer.postMessage('shift-enter')
    await screen.findByText('Enter 换行，Shift+Enter 发送')
    fireEvent.keyDown(input, {key: 'Enter', shiftKey: true})
    expect(await screen.findByText('滚动核对原始凭证')).toBeVisible()
    expect(snapshot.chatBodies).toMatchObject([{sessionId: 'main', text: '滚动核对原始凭证'}])
    fireEvent(window, new StorageEvent('storage', {key: 'simo.composer.sendMode', newValue: 'enter'}))
    expect(screen.getByText('Enter 发送，Shift+Enter 换行')).toBeVisible()
    app.unmount()
  } finally {
    vi.useRealTimers()
    peer.close()
    vi.unstubAllGlobals()
    vi.stubGlobal('WebSocket', MockWebSocket)
  }
})

it('时间轴在上滑时锚定所选消息，新消息不抢焦点，回到底部广播并持久更新', async () => {
  const upstream = new NativeChannel('simo.tab-sync.v1')
  const cursorFrames: Array<{type: string; sessionId?: string; at?: number}> = []
  upstream.addEventListener('message', event => cursorFrames.push(event.data))
  vi.stubGlobal('BroadcastChannel', NativeChannel)
  snapshot.messages.main.push({id: 'second-note', sessionId: 'main', role: 'agent', text: '上一笔核查', at: at + 3, status: 'done'})
  try {
    const app = await launch()
    const scroller = screen.getByLabelText('当前会话消息').querySelector<HTMLElement>('.conversation-scroll')!
    Object.defineProperties(scroller, {scrollHeight: {value: 800}, clientHeight: {value: 320}})
    const timeline = screen.getByRole('navigation', {name: '消息时间轴'})
    const [first, second] = within(timeline).getAllByRole('button')
    vi.spyOn(first, 'getBoundingClientRect').mockReturnValue(new DOMRect(20,20,20,4))
    vi.spyOn(second, 'getBoundingClientRect').mockReturnValue(new DOMRect(20,40,20,4))
    const firstMessage = document.querySelector<HTMLElement>('[data-timeline-message="main-1"]')!
    const secondMessage = document.querySelector<HTMLElement>('[data-timeline-message="second-note"]')!
    vi.spyOn(firstMessage, 'getBoundingClientRect').mockReturnValue(new DOMRect(0,0,20,20))
    vi.spyOn(secondMessage, 'getBoundingClientRect').mockReturnValue(new DOMRect(0,180,20,20))
    fireEvent(timeline, new MouseEvent('pointermove', {bubbles:true, clientY:42}))
    expect(await screen.findByRole('tooltip')).toHaveTextContent('上一笔核查')
    expect(second).toHaveAttribute('aria-describedby', 'timeline-tip')
    fireEvent.mouseLeave(timeline)
    await waitFor(() => expect(screen.queryByRole('tooltip')).toBeNull())
    fireEvent.click(timeline, {clientY: 42})
    expect(second).toHaveAttribute('aria-current', 'true')
    fireEvent.wheel(scroller, {deltaY: -100})
    scroller.scrollTop = 100
    fireEvent.scroll(scroller)
    expect(first).toHaveAttribute('aria-current', 'true')
    const persistedBefore = snapshot.readCalls.length
    const newest = {id: 'after-scroll', sessionId: 'main', role: 'agent' as const, text: '最新账本结果', at: at + 90, status: 'done' as const}
    snapshot.messages.main.push(newest)
    frame('message.created', newest, 181)
    const returnButton = await screen.findByRole('button', {name: /回到底部.*新消息/})
    expect(screen.getByText('最新账本结果')).toBeVisible()
    expect(snapshot.readCalls).toHaveLength(persistedBefore)
    expect(first).toHaveAttribute('aria-current', 'true')
    fireEvent.click(returnButton)
    await waitFor(() => expect(snapshot.readCalls).toHaveLength(persistedBefore + 1))
    await waitFor(() => expect(cursorFrames).toContainEqual(expect.objectContaining({type:'read_cursor_changed', sessionId:'main', at:newest.at})))
    upstream.postMessage({type:'read_cursor_changed', sessionId:'main', at:newest.at - 1, tabId:'older-tab'})
    expect(screen.queryByRole('button', {name: /回到底部.*新消息/})).toBeNull()
    app.unmount()
  } finally {
    upstream.close()
    vi.unstubAllGlobals()
    vi.stubGlobal('WebSocket', MockWebSocket)
  }
})

it('恢复已归档的上次选中项时回到主会话，首屏消息和规格分别失败后可独立重读', async () => {
  localStorage.setItem('simo.active-session', 'child')
  snapshot.tree[0].children![0].archived = 1
  snapshot.messageFail = true
  let failProjection = true
  let goal = '可读取的规格输入'
  const observed: Array<{owner: string; limit: string|null; previous: string|null}> = []
  server.use(
    http.get(`${scoped}/spec-projection`, ({params, request}) => {
      const owner = String(params.owner)
      const limit = new URL(request.url).searchParams.get('taskLimit')
      const previous = request.headers.get('if-none-match')
      observed.push({owner, limit, previous})
      if (limit === '3' && owner === 'main' && failProjection) return HttpResponse.json({error: 'temporary'}, {status: 502})
      if (previous === '"audited-spec"') return new HttpResponse(null, {status: 304})
      return HttpResponse.json({...projection(owner), goal: {text: goal}, constraints: [{text: '冻结账期'}]}, {headers:{ETag: '"audited-spec"'}})
    }),
  )
  render(<App />)
  const conversation = within(await screen.findByLabelText('当前会话消息'))
  const noMessage = await conversation.findByText('消息加载失败')
  expect(noMessage).toBeVisible()
  expect(await right().findByText('右栏加载失败')).toBeVisible()
  expect(row('main')).toHaveAttribute('aria-current', 'page')
  expect(localStorage.getItem('simo.active-session')).toBe('main')
  snapshot.messageFail = false
  fireEvent.click(conversation.getByRole('button', {name: '重试'}))
  expect(await screen.findByText('主会话消息')).toBeVisible()
  expect(right().getByText('右栏加载失败')).toBeVisible()
  failProjection = false
  fireEvent.click(right().getByRole('button', {name: '重试'}))
  expect(await right().findByText('可读取的规格输入')).toBeVisible()
  expect(right().getByText('冻结账期')).toBeVisible()
  goal = '304 不得改变原规格'
  frame('reply.done', {id:'persisted-reply', sessionId:'main'}, 441)
  await waitFor(() => expect(observed).toContainEqual({owner:'main', limit:'3', previous:'"audited-spec"'}))
  expect(right().getByText('可读取的规格输入')).toBeVisible()
  expect(right().queryByText(goal)).toBeNull()
  expect(observed.filter(item => item.limit === '1').every(item => item.previous === null)).toBe(true)
})

it('短周期断线最多重连五次，超过预算显示连接关闭，换会话重新建立独立订阅', async () => {
  vi.useFakeTimers({toFake:['setTimeout','clearTimeout']})
  try {
    render(<App />)
    await vi.waitFor(() => expect(screen.getByText('主会话消息')).toBeVisible())
    for (let attempt = 0; attempt < 5; attempt += 1) {
      const current = wire()
      await vi.waitFor(() => expect(current.sent.map(raw => JSON.parse(raw))).toContainEqual({type:'subscribe', data:{sessionId:'main', ack:true}}))
      await act(async () => {
        current.emit('close', {})
        await new Promise<void>(resolve => setImmediate(resolve))
      })
      expect(screen.getAllByText(/重连中/).length).toBeGreaterThan(0)
      await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
      expect(MockWebSocket.instances).toHaveLength(attempt + 2)
    }
    await vi.waitFor(() => expect(wire().sent.some(raw => JSON.parse(raw).type === 'subscribe')).toBe(true))
    act(() => wire().emit('close', {}))
    await vi.waitFor(() => expect(within(document.querySelector<HTMLElement>('.topbar')!).getByText('连接已关闭')).toBeVisible())
    await act(async () => { await vi.advanceTimersByTimeAsync(6000) })
    expect(MockWebSocket.instances).toHaveLength(6)
    fireEvent.click(row('child'))
    await vi.waitFor(() => expect(screen.getByText('子会话消息')).toBeVisible())
    await vi.waitFor(() => expect(wire().sent.map(raw=>JSON.parse(raw))).toContainEqual({type:'subscribe', data:{sessionId:'child', ack:true}}))
    expect(within(document.querySelector<HTMLElement>('.topbar')!).getByText('已连接')).toBeVisible()
  } finally {
    vi.useRealTimers()
  }
})

it('切换多个会话后最近的投影校验仍命中，首个会话回到已淘汰投影时重新拿到新目标', async () => {
  const calls:Array<{id:string; tag:string|null}> = []
  const depths = Array.from({length: 9}, (_,index) => 'cache-' + index)
  depths.forEach((id,index) => {
    snapshot.tree[0].children?.push({id, title:'分区 ' + index, parentId:'main', createdAt:at + index, archived:0, pinned:false})
    snapshot.messages[id] = [{id:id + '-msg', sessionId:id, role:'user', text:'分区账本 ' + index, at:at + index, status:'done'}]
  })
  let activeGoal = '首区审计中'
  server.use(http.get(`${scoped}/spec-projection`, ({params, request}) => {
    const id = String(params.owner)
    if (new URL(request.url).searchParams.get('taskLimit') !== '3') return HttpResponse.json(projection(id))
    const tag = request.headers.get('if-none-match')
    calls.push({id, tag})
    const etag = `"${id}-audit"`
    if (tag === etag) return new HttpResponse(null, {status:304, headers:{ETag:etag}})
    return HttpResponse.json({...projection(id), goal:id === 'cache-0' ? activeGoal : '核对分区 ' + id},
      {headers:{ETag:etag}})
  }))
  await launch()
  for (const id of depths) {
    fireEvent.click(row(id))
    await right().findByText(id === 'cache-0' ? activeGoal : '核对分区 ' + id)
  }
  fireEvent.click(row('cache-7'))
  await waitFor(() => expect(calls).toContainEqual({id:'cache-7', tag:'"cache-7-audit"'}))
  expect(right().getByText('核对分区 cache-7')).toBeVisible()
  activeGoal = '首区审计完成'
  fireEvent.click(row('cache-0'))
  expect(await right().findByText(activeGoal)).toBeVisible()
  expect(calls.filter(call=>call.id === 'cache-0')).toEqual(Array(2).fill({id:'cache-0', tag:null}))
  expect(right().queryByText('首区审计中')).toBeNull()
})

it('同一表单操作遇到幂等占位时保留多行数据，成功回读已提交版本避免重复提交', async () => {
  const operations: unknown[] = []
  const active = {id:'reconcile-form', sessionId:'main', messageId:'reconcile-msg', version:1, status:'active',
    schema:{title:'对账签名', blocks:[{id:'note-block', type:'form', props:{fields:[
      {kind:'textarea', label:'对账说明', name:'notes'},
      {kind:'select', label:'结果', name:'result', options:['复核通过','重开核查']},
    ]}, actions:[{id:'confirm-reconciliation',label:'确认'}]}]}}
  snapshot.messages.main.push({id:'reconcile-msg',sessionId:'main',role:'agent',text:'请补齐签名',status:'done',at:at + 18,cards:[active]})
  server.use(http.post('/api/cards/reconcile-form/actions/confirm-reconciliation', async ({request}) => {
    operations.push(await request.json())
    if (operations.length === 1) return HttpResponse.json({code:'CARD_ACTION_IN_PROGRESS'}, {status:409})
    snapshot.messages.main = snapshot.messages.main.map(message => message.id !== 'reconcile-msg' ? message : {
      ...message, cards:[{...active, status:'completed',version:2}],
    })
    return new HttpResponse(null, {status:204})
  }))
  await launch()
  const form = within(screen.getByText('对账签名').closest('[data-kind="card"]')!)
  const note = form.getByRole('textbox',{name:'对账说明'})
  fireEvent.change(note,{target:{value:'根据账本\n与银行回单一致'}})
  fireEvent.change(form.getByRole('combobox',{name:'结果'}),{target:{value:'复核通过'}})
  fireEvent.click(form.getByRole('button',{name:'确认'}))
  expect(await form.findByRole('alert')).toHaveTextContent('处理中，请稍后重试')
  expect(note).toHaveValue('根据账本\n与银行回单一致')
  expect(form.getByRole('combobox',{name:'结果'})).toHaveValue('复核通过')
  fireEvent.click(form.getByRole('button',{name:'重试'}))
  expect(await form.findByText('completed · v2')).toBeVisible()
  expect(form.getByRole('button',{name:'确认'})).toBeDisabled()
  expect(operations).toEqual(Array(2).fill({payload:{notes:'根据账本\n与银行回单一致',result:'复核通过'}}))
})

it('切换会话会恢复自己先前浏览的滚动位置，避免把旧消息位置带进另一会话', async () => {
  snapshot.messages.main.push({id:'local-history', sessionId:'main', role:'agent', text:'上一页的核对说明', status:'done', at:at + 4})
  await launch()
  const chat = () => screen.getByLabelText('当前会话消息').querySelector<HTMLElement>('.conversation-scroll')!
  const addDimensions = (node:HTMLElement) => {
    Object.defineProperties(node, {scrollHeight:{configurable:true, value:840}, clientHeight:{configurable:true, value:360}})
  }
  const main = chat()
  addDimensions(main)
  await waitFor(() => expect(main.scrollTop).toBe(840))
  main.scrollTop = 108
  fireEvent.scroll(main)
  expect(screen.getByRole('button',{name:'回到底部'})).toBeVisible()
  fireEvent.click(row('child'))
  await screen.findByText('子会话消息')
  const child = chat()
  addDimensions(child)
  child.scrollTop = 350
  fireEvent.scroll(child)
  fireEvent.click(row('main'))
  await screen.findByText('上一页的核对说明')
  await waitFor(() => expect(chat().scrollTop).toBe(108))
  expect(row('main')).toHaveAttribute('aria-current','page')
  fireEvent.click(row('child'))
  await screen.findByText('子会话消息')
  await waitFor(() => expect(chat().scrollTop).toBe(350))
  expect(screen.queryByText('上一页的核对说明')).toBeNull()
})

it('远端只读光标抵达后清掉距离底部的新消息提醒，旧协议帧不覆盖本标签更晚的光标', async () => {
  const peer = new NativeChannel('simo.tab-sync.v1')
  const outbound: Array<{type:string; at:number; sessionId:string}> = []
  peer.addEventListener('message', event => outbound.push(event.data))
  vi.stubGlobal('BroadcastChannel', NativeChannel)
  try {
    const app = await launch()
    const scroller = document.querySelector<HTMLElement>('.conversation-scroll')!
    Object.defineProperties(scroller, {scrollHeight:{value:800}, clientHeight:{value:320}})
    await waitFor(() => expect(scroller.scrollTop).toBe(800))
    await act(async () => { await new Promise<void>(resolve => requestAnimationFrame(() => resolve())) })
    scroller.scrollTop = 80
    fireEvent.scroll(scroller)
    const record = (id:string, time:number, text:string) => {
      const message = {id, sessionId:'main', role:'agent' as const, status:'done' as const, text, at:time}
      snapshot.messages.main.push(message)
      frame('message.created', message, time - at)
    }
    record('read-first', at + 80, '第一个后台检验结果')
    await screen.findByRole('button',{name:/回到底部.*新消息/})
    const lastStoredRead = snapshot.readCalls.length
    peer.postMessage({type:'read_cursor_changed', sessionId:'main', at:at + 80, tabId:'peer-one', opId:'first'})
    await waitFor(() => expect(screen.queryByRole('button',{name:/回到底部.*新消息/})).toBeNull())
    expect(scroller.scrollTop).toBe(80)
    record('read-second', at + 100, '第二个后台检验结果')
    await screen.findByRole('button',{name:/回到底部.*新消息/})
    peer.postMessage({type:'read_cursor_changed', sessionId:'main', at:at + 30, opId:'old-peer'})
    peer.postMessage({type:'read_cursor_changed', sessionId:'child', at:at + 120, opId:'other-scope'})
    await act(async () => { await new Promise<void>(resolve => setImmediate(resolve)) })
    expect(screen.getByRole('button',{name:/回到底部.*新消息/})).toBeVisible()
    expect(snapshot.readCalls).toHaveLength(lastStoredRead)
    expect(outbound.filter(item => item.type === 'read_cursor_changed' && item.sessionId === 'main' && item.at >= at + 80)).toHaveLength(0)
    app.unmount()
  } finally {
    peer.close()
    vi.unstubAllGlobals()
    vi.stubGlobal('WebSocket', MockWebSocket)
  }
})

it('活动会话在搜索结果中标读失败仍可打开，实时刷新保留查询和结果，随后按真实回执清除读点', async () => {
  const searchable = snapshot.tree[0].children![0]
  searchable.title = '账本专项核对'
  searchable.hasUnread = true
  const queries:Array<{text:string|null; tag:string|null}> = []
  let failSearch = false
  let unreadWrites = 0
  server.use(
    http.get('/api/sessions', ({request}) => {
      const query = new URL(request.url).searchParams.get('q')
      const tag = request.headers.get('if-none-match')
      queries.push({text:query, tag})
      if (failSearch) return HttpResponse.json({error:'query unavailable'},{status:503})
      const etag = '"finance-query"'
      if (tag === etag) return new HttpResponse(null,{status:304})
      return HttpResponse.json({sessions:[searchable]},{headers:{ETag:etag}})
    }),
    http.post(`${scoped}/read`, ({params}) => {
      if (params.owner === 'child') {
        unreadWrites += 1
        if (unreadWrites === 1) return HttpResponse.json({error:'read unavailable'},{status:503})
        searchable.hasUnread = false
      }
      return new HttpResponse(null,{status:204})
    }),
  )
  await launch()
  const search = sidebar().getByRole('textbox',{name:'搜索会话'})
  fireEvent.change(search,{target:{value:'账本专项'}})
  await waitFor(() => expect(queries).toEqual([{text:'账本专项',tag:null}]))
  expect(await sidebar().findByText('账本专项核对')).toBeVisible()
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
  fireEvent.click(row('child'))
  expect(await screen.findByText('子会话消息')).toBeVisible()
  const failure = await screen.findByText(/标记已读失败/)
  expect(failure).toBeVisible()
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
  fireEvent.click(failure)
  expect(screen.queryByText(/标记已读失败/)).toBeNull()
  failSearch = true
  frame('session_unread',{sessionId:'child'})
  await waitFor(() => expect(queries).toEqual([{text:'账本专项',tag:null},{text:'账本专项',tag:'"finance-query"'}]))
  expect(search).toHaveValue('账本专项')
  expect(row('child')).toHaveAttribute('aria-current','page')
  failSearch = false
  frame('session_unread',{sessionId:'child'})
  await waitFor(() => expect(queries).toHaveLength(3))
  expect(queries[2]).toEqual({text:'账本专项',tag:'"finance-query"'})
  expect(row('child')).toHaveAttribute('aria-current','page')
  fireEvent.change(search,{target:{value:''}})
  fireEvent.click(row('main'))
  await screen.findByText('主会话消息')
  fireEvent.click(row('child'))
  await screen.findByText('子会话消息')
  await waitFor(() => expect(within(row('child')).queryByLabelText('未读')).toBeNull())
  expect(unreadWrites).toBe(2)
})

it('会话树加载完成但统计源无数据时提示不可用，不把缺失数据写成零', async () => {
  server.use(http.get('/api/stats', () => HttpResponse.json({ buckets: null, totals: null })))
  await launch()
  const panel = sidebar()
  const quota = within(panel.getByText('本月用量').closest('.quota') as HTMLElement)
  expect(await quota.findByText('统计加载失败')).toBeVisible()
  expect(quota.getByText('—')).toBeVisible()
  expect(quota.queryByText(/0 条消息|归档 0|^0$/)).toBeNull()
  expect(row('main')).toBeVisible()
})

it('一键新建失败保留当前会话和未发文字，一次人工重试选中唯一新草稿', async () => {
  const id = 'created-after-failure'
  const original = '没有发出的核对说明'
  const bodies: unknown[] = []
  server.use(http.post('/api/sessions', async ({ request }) => {
    bodies.push(await request.json())
    if (bodies.length === 1) return HttpResponse.json({ error: 'new session unavailable' }, { status: 500 })
    return HttpResponse.json({ session: { id }, draft: true }, { status: 201 })
  }))
  await launch()
  fireEvent.change(editor(), { target: { value: original } })
  const initialRows = document.querySelectorAll('.session-row').length
  const create = sidebar().getAllByRole('button', { name: '新建会话' })[0]
  fireEvent.click(create)
  await screen.findByText(/请求失败（500）/)
  expect(screen.getAllByText(/请求失败（500）/)).toHaveLength(1)
  expect(row('main')).toHaveAttribute('aria-current', 'page')
  expect(editor()).toHaveValue(original)
  expect(document.querySelectorAll('.session-row')).toHaveLength(initialRows)
  expect(bodies).toEqual([{ parentId: 'main', title: '新会话' }])

  fireEvent.click(create)
  await waitFor(() => expect(row(id)).toHaveAttribute('aria-current', 'page'))
  expect(screen.queryByText(/请求失败（500）/)).toBeNull()
  expect(document.querySelectorAll('.session-row')).toHaveLength(initialRows + 1)
  expect(bodies).toEqual([{ parentId: 'main', title: '新会话' }, { parentId: 'main', title: '新会话' }])
})
