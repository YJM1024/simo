import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import * as api from './api'
import { MockWebSocket } from './App.test-utils'

const transport = vi.fn<typeof fetch>()
const json = (body: unknown, tag?: string) => Response.json(body, tag ? { headers: { ETag: tag } } : undefined)
const conditional = (tag?: string) => new Response(null, { status: 304, headers: tag ? { ETag: tag } : undefined })
const tag = () => new Headers(transport.mock.calls.at(-1)?.[1]?.headers).get('If-None-Match')
beforeEach(() => {
  transport.mockReset()
  vi.stubGlobal('fetch', transport)
  api.invalidateSessionListCache()
  api.invalidateSpecProjectionCache()
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

it('标题搜索正确编码，各 URL 缓存不同标签；304保留同一数组，成功写入失效，失败保留', async () => {
  transport.mockResolvedValueOnce(json({ sessions: [{ id: 'one' }] }, '"s1"'))
  const first = await api.listSessions('  票 & 据  ')
  expect(transport.mock.calls[0][0]).toBe('/api/sessions?q=' + encodeURIComponent('票 & 据'))
  expect(tag()).toBeNull()
  transport.mockResolvedValueOnce(conditional('"s2"'))
  const cached = await api.listSessions('票 & 据')
  expect(tag()).toBe('"s1"')
  expect(cached.sessions).toBe(first.sessions)
  expect(cached.notModified).toBe(true)
  transport.mockResolvedValueOnce(new Response('temporary', { status: 500 }))
  await expect(api.renameSession('one', '新名')).rejects.toMatchObject({ status: 500 })
  transport.mockResolvedValueOnce(conditional())
  await api.listSessions('票 & 据')
  expect(tag()).toBe('"s2"')
  transport.mockResolvedValueOnce(new Response(null, { status: 204 }))
  await api.pinSession('one')
  transport.mockResolvedValueOnce(json({ sessions: [] }))
  await api.listSessions('票 & 据')
  expect(tag()).toBeNull()
})

it('搜索只保留最近八份；无标签新响应与请求树均不复用其他关键词', async () => {
  for (let i = 0; i < 9; i++) {
    transport.mockResolvedValueOnce(json({ sessions: [] }, 'revision' + i))
    await api.listSessions('词' + i)
  }
  transport.mockResolvedValueOnce(json({ sessions: [] }))
  await api.listSessions('词0')
  expect(tag()).toBeNull()
  transport.mockResolvedValueOnce(json({ sessions: [] }))
  await api.listSessions('词1')
  expect(tag()).toBe('revision1')
  transport.mockResolvedValueOnce(json({ sessions: [] }))
  await api.listSessions('词1')
  expect(tag()).toBeNull()
  transport.mockResolvedValueOnce(json({ tree: [] }))
  await api.listSessions(' ')
  expect(transport.mock.calls.at(-1)?.[0]).toBe('/api/sessions/tree')
})

it('目标投影以会话和 taskLimit 分键，读取未命中、304命中与探测均不污染其他缓存', async () => {
  expect(api.peekSpecProjection('a')).toBeNull()
  const payload = { goal: { text: '核算', achieved: false }, constraints: [{ text: '人民币' }], inputs: ['账单'] }
  transport.mockResolvedValueOnce(json(payload, 'p1'))
  const first = (await api.getSpecProjection('a')).projection
  expect(first).toMatchObject({ goal: '核算', constraints: ['人民币'], inputs: ['账单'] })
  expect(api.peekSpecProjection('a')).toBe(first)
  transport.mockResolvedValueOnce(conditional('p2'))
  expect((await api.getSpecProjection('a')).projection).toBe(first)
  expect(tag()).toBe('p1')
  transport.mockResolvedValueOnce(json({ ...payload, goal: null }, 'p50'))
  await api.getSpecProjection('a', 50)
  expect(tag()).toBeNull()
  transport.mockResolvedValueOnce(json({ ...payload, goal: '探测' }, 'probe'))
  await api.getSpecProjection('a', 3, false)
  expect(tag()).toBeNull()
  expect(api.peekSpecProjection('a')).toBe(first)
  transport.mockResolvedValueOnce(json(payload))
  await api.getSpecProjection('a')
  expect(tag()).toBe('p2')
  expect(api.peekSpecProjection('a')).toBeNull()
  expect(api.peekSpecProjection('a', 50)).toMatchObject({ goal: null })
  for (let i = 0; i < 9; i++) {
    transport.mockResolvedValueOnce(json(payload, 'tag' + i))
    await api.getSpecProjection('s' + i)
  }
  expect(api.peekSpecProjection('s0')).toBeNull()
  expect(api.peekSpecProjection('s1')).toBeTruthy()
})

it.each([
  [404, '', undefined, '任务不存在'],
  [403, 'permission_denied', undefined, '没有权限执行该任务操作'],
  [409, 'task_state_conflict', 'failed', '任务状态已变化（当前失败），请刷新后重试'],
  [409, 'task_state_conflict', 'new-status', '任务状态已变化，请刷新后重试'],
  [409, 'mutation_in_progress', undefined, '同一操作正在处理中，请稍后重试'],
  [503, 'unavailable', undefined, '请求失败（503），请稍后重试'],
] as const)('任务详情将 %s/%s 状态转换为可操作的错误', async (status, code, currentStatus, message) => {
  transport.mockResolvedValueOnce(Response.json({ code, currentStatus }, { status }))
  await expect(api.getTaskDetail('s', 't')).rejects.toMatchObject({ message, status })
})

it('失败请求不返回伪数据，交互卡冲突和交付物读取失败可以区分', async () => {
  transport.mockRejectedValueOnce(new TypeError('offline'))
  await expect(api.listMessages('x')).rejects.toMatchObject({
    status: 0,
    message: '网络请求失败，请检查连接后重试',
  })
  transport.mockResolvedValueOnce(Response.json({ code: 'CARD_ACTION_IN_PROGRESS' }, { status: 409 }))
  await expect(api.submitCardAction('k', '提交', { name: '表' })).rejects.toMatchObject({
    code: 'CARD_ACTION_IN_PROGRESS',
    status: 409,
    message: '处理中，请稍后重试',
  })
  transport.mockResolvedValueOnce(new Response('failure', { status: 502 }))
  await expect(api.getArtifactContent('doc')).rejects.toThrow('502')
  transport.mockResolvedValueOnce(new Response('精确正文'))
  expect(await api.getArtifactContent('doc/附件')).toBe('精确正文')
  expect(transport.mock.calls.at(-1)?.[0]).toBe('/api/artifacts/' + encodeURIComponent('doc/附件') + '/content')
})

it('任务读写请求编码所有来源 ID、分页、过滤以及原因，确认/拒绝只走所属会话', async () => {
  transport.mockImplementation(async () => json({ ok: true }))
  const session = '会话/甲',
    task = 't#1',
    q = '/api/sessions/' + encodeURIComponent(session),
    encoded = encodeURIComponent(task)
  await api.listSessionTasks(session, {
    status: 'running',
    mode: 'plan',
    batchId: 'b#1',
    limit: 11,
    before: 'p/1',
  })
  expect(new URL(String(transport.mock.calls.at(-1)?.[0]), 'http://local').searchParams.toString()).toBe(
    'status=running&mode=plan&batchId=b%231&limit=11&before=p%2F1'
  )
  await api.getTaskDetail(session, task, { traceLimit: 50, traceBefore: '31' })
  await api.getTaskGraph(session, { batchId: 'b#1' })
  await api.getSessionDeliverables(session, { taskId: task, before: 'p/1', limit: 20 })
  await api.decideTaskConfirmation(session, task, 'cancel')
  await api.resumeTask(session, task, '补充额度')
  await api.confirmTaskPlan(session, 'p/1')
  await api.rejectTaskPlan(session, 'p/1', '范围外')
  expect(
    transport.mock.calls
      .slice(1)
      .map(([path, init]) => [path, init?.method ?? 'GET', init?.body ? JSON.parse(String(init.body)) : null])
  ).toEqual([
    [q + '/tasks/' + encoded + '?traceLimit=50&traceBefore=31', 'GET', null],
    [q + '/tasks/graph?batchId=b%231', 'GET', null],
    [q + '/deliverables?taskId=t%231&limit=20&before=p%2F1', 'GET', null],
    [q + '/tasks/' + encoded + '/confirmation', 'POST', { decision: 'cancel' }],
    [q + '/tasks/' + encoded + '/resume', 'POST', { reason: '补充额度' }],
    [q + '/task-plans/p%2F1/confirm', 'POST', null],
    [q + '/task-plans/p%2F1/reject', 'POST', { reason: '范围外' }],
  ])
})

it('聊天、草稿、只读祖先和直接子会话使用准确作用域，附件与幂等键随发送一起提交', async () => {
  transport.mockImplementation(async () => json({ ok: true }))
  const id = 's/我',
    encoded = encodeURIComponent(id)
  await api.createSessionDraft(id, '草稿')
  await api.sendChat(id, '核对', 'uuid', ['附件'])
  await api.markSessionRead(id)
  await api.getAllSessionMessages(id)
  await api.getSessionChildren(id)
  await api.archiveSession(id)
  await api.unarchiveSession(id)
  await api.unpinSession(id)
  const calls = transport.mock.calls
  expect(calls.map(([path]) => path)).toEqual([
    '/api/sessions',
    '/api/chat',
    '/api/sessions/' + encoded + '/read',
    '/api/sessions/' + encoded + '/messages?scope=all',
    '/api/sessions/' + encoded + '/children',
    '/api/sessions/' + encoded + '/archive',
    '/api/sessions/' + encoded + '/unarchive',
    '/api/sessions/' + encoded + '/unpin',
  ])
  expect(JSON.parse(String(calls[0][1]?.body))).toEqual({ parentId: id, title: '草稿' })
  expect(JSON.parse(String(calls[1][1]?.body))).toEqual({
    sessionId: id,
    text: '核对',
    clientMutationId: 'uuid',
    attachments: ['附件'],
  })
  expect(calls[2][1]?.body).toBeUndefined()
})

it('实时订阅用日志数字游标续接，过滤其他会话正文和非法帧；连续失败有上限，关闭后拒绝晚帧', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('WebSocket', MockWebSocket)
  MockWebSocket.instances = []
  const handlers = {
    onStatus: vi.fn(),
    onDelta: vi.fn(),
    onEvent: vi.fn(),
    onCursor: vi.fn(),
    onError: vi.fn(),
    since: () => 100,
  }
  const connection = api.connectEvents('s/1', handlers)
  await Promise.resolve()
  const first = MockWebSocket.instances[0]
  expect(first.url).toMatch(/sessionId=s%2F1$/)
  expect(JSON.parse(first.sent[0])).toEqual({ type: 'subscribe', data: { sessionId: 's/1', since: 100 } })
  connection.stop('m1')
  expect(JSON.parse(first.sent[1])).toEqual({ type: 'correct', data: { sessionId: 's/1', messageId: 'm1' } })
  first.emit('message', { data: 'malformed' })
  first.emit('message', {
    data: JSON.stringify({ type: 'reply.done', id: 102, data: { id: 'other', sessionId: 'unrelated' } }),
  })
  expect(handlers.onCursor).toHaveBeenCalledWith(102)
  expect(handlers.onEvent).not.toHaveBeenCalled()
  first.emit('message', { data: JSON.stringify({ type: 'error', data: { message: '订阅失败' } }) })
  expect(handlers.onError).toHaveBeenCalledWith('订阅失败')
  for (let i = 0; i < 6; i++) {
    MockWebSocket.instances.at(-1)!.emit('close', {})
    await vi.advanceTimersByTimeAsync(5000)
  }
  expect(MockWebSocket.instances).toHaveLength(6)
  expect(handlers.onStatus).toHaveBeenLastCalledWith('closed')
  connection.close()
  first.emit('message', { data: JSON.stringify({ type: 'reply.delta', data: { id: 'm1', delta: '晚到' } }) })
  expect(handlers.onDelta).not.toHaveBeenCalled()
})

it('只有当前连接所属会话的订阅确认才能触发一次对账，且确认不推进事件游标', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('WebSocket', MockWebSocket)
  MockWebSocket.instances = []
  const handlers = { onDelta: vi.fn(), onStatus: vi.fn(), onSubscribed: vi.fn(), onCursor: vi.fn(), since: () => 33 }
  const connection = api.connectEvents('current', handlers)
  const emit = (socket: MockWebSocket, type: string, sessionId: string) =>
    socket.emit('message', { data: JSON.stringify({ type, data: { sessionId } }) })
  try {
    await Promise.resolve()
    const first = MockWebSocket.instances[0]
    expect(JSON.parse(first.sent[0])).toEqual({ type: 'subscribe', data: { sessionId: 'current', since: 33, ack: true } })
    emit(first, 'hello', 'current')
    emit(first, 'subscribed', 'other')
    expect(handlers.onSubscribed).not.toHaveBeenCalled()
    emit(first, 'subscribed', 'current')
    emit(first, 'subscribed', 'current')
    expect(handlers.onSubscribed).toHaveBeenCalledTimes(1)
    first.emit('close', {})
    await vi.advanceTimersByTimeAsync(800)
    const second = MockWebSocket.instances[1]
    emit(first, 'subscribed', 'current')
    expect(handlers.onSubscribed).toHaveBeenCalledTimes(1)
    second.emit('message', { data: JSON.stringify({ type: 'subscribed', id: 99, data: { sessionId: 'current' } }) })
    expect(handlers.onSubscribed).toHaveBeenCalledTimes(2)
    expect(handlers.onCursor).not.toHaveBeenCalled()
    connection.close()
    emit(second, 'subscribed', 'current')
    expect(handlers.onSubscribed).toHaveBeenCalledTimes(2)
  } finally {
    connection.close()
  }
})

it('长期连接在15秒后重置重试预算，区分提示、任务增量和已读标记', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('WebSocket', MockWebSocket)
  MockWebSocket.instances = []
  const handlers = { onDelta: vi.fn(), onStatus: vi.fn(), onEvent: vi.fn(), onError: vi.fn() }
  const client = api.connectEvents('s', handlers)
  try {
    await Promise.resolve()
    const socket = MockWebSocket.instances[0]
    const emit = (type: string, data: object, id = 1) =>
      socket.emit('message', { data: JSON.stringify({ type, data, id }) })
    emit('session_read', { sessionId: 's' })
    emit('session_unread', { sessionId: 'other' })
    emit('view.updated', { sessionId: 's', pageId: 'pg' })
    emit('view.updated', { sessionId: 'other', pageId: 'no' })
    emit('followup.updated', { sourceSessionId: 's', childSessionId: 'branch' })
    emit('task.trace', { sessionId: 's', taskId: 't', seq: 53, text: '读到凭证' })
    emit('task.step', { sessionId: 's', taskId: 't', seq: 3, stepId: 'third', status: 'done' })
    emit('reply.retracted', { sessionId: 's', id: 'msg' })
    emit('reply.delta', { sessionId: 's', id: 'm2', delta: '可见' })
    const updates = handlers.onEvent.mock.calls.map((args) => args[0])
    expect(updates.map((u) => [u.type, u.id])).toEqual([
      ['session_read', 's'],
      ['session_unread', 'other'],
      ['view.updated', 'pg'],
      ['followup.updated', 's'],
      ['task.trace', 't'],
      ['task.step', 't'],
      ['reply.retracted', 'msg'],
    ])
    expect(updates[4].data.traceSeq).toBe(53)
    expect(updates[5].data.stepSeq).toBeUndefined()
    expect(handlers.onDelta).toHaveBeenCalledWith({ sessionId: 's', id: 'm2', delta: '可见' })
    await vi.advanceTimersByTimeAsync(15000)
    socket.emit('close', {})
    await vi.advanceTimersByTimeAsync(799)
    expect(MockWebSocket.instances).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(MockWebSocket.instances).toHaveLength(2)
  } finally {
    client.close()
  }
})

it('会话摘要、用量、统计和正文查找使用各自公开的只读接口与正确作用域', async () => {
  transport.mockImplementation(async () => json({}))
  const id = 's/子',
    s = encodeURIComponent(id)
  await api.getOverview(id)
  await api.getTasks(id)
  await api.getArtifacts(id)
  await api.getPermissions(id)
  await api.getUsage()
  await api.getStats('tokens')
  await api.searchMessages('车票?')
  await api.getDeliverables()
  await api.getMetrics('30d', 'Asia/Shanghai')
  expect(transport.mock.calls.map((c) => c[0])).toEqual([
    '/api/sessions/' + s + '/overview',
    '/api/tasks?sessionId=' + s,
    '/api/sessions/' + s + '/artifacts',
    '/api/permissions?sessionId=' + s,
    '/api/usage',
    '/api/stats?metric=tokens&granularity=day',
    '/api/messages/search?q=' + encodeURIComponent('车票?'),
    '/api/deliverables',
    '/api/metrics?range=30d&tz=Asia%2FShanghai',
  ])
})

it('任务生命周期命令编码所属会话和任务，重试和取消区分 HTTP 错误与成功', async () => {
  transport.mockResolvedValueOnce(json({ ok: true }))
  await expect(api.changeTaskState('采购/一', '任务 1', 'retry')).resolves.toEqual({ ok: true })
  expect(transport.mock.calls[0][0]).toBe(
    '/api/sessions/' + encodeURIComponent('采购/一') + '/tasks/' + encodeURIComponent('任务 1') + '/retry'
  )
  expect(transport.mock.calls[0][1]?.method).toBe('POST')
  transport.mockResolvedValueOnce(new Response(null, { status: 409 }))
  await expect(api.changeTaskState('home', 'task', 'cancel')).rejects.toThrow()
  expect(transport.mock.calls.at(-1)?.[0]).toBe('/api/sessions/home/tasks/task/cancel')
})
