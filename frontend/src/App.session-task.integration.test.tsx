import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { BroadcastChannel as NativeChannel } from 'node:worker_threads'
import { setupServer } from 'msw/node'
import { afterAll, afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest'
import App from './app'
import { request } from './api'
import { appHandlers, at, createSnapshot, MockWebSocket, projection } from './App.test-utils'
import type { TaskPlan, TaskView } from './types'

const server = setupServer()
let data: ReturnType<typeof createSnapshot>
let rows: TaskView[]
let relations: Array<{
  id: string
  sourceSessionId: string
  sourceMessageId: string
  childSessionId: string
  taskId: string
  status: string
  title: string
  summary: string
}>
const newTask = (sessionId: string): TaskView => ({
  id: 'review',
  sessionId,
  title: '验证价差',
  mode: 'plan',
  status: 'done',
  displayStatus: 'done',
  createdAt: at,
  updatedAt: at,
  progress: 100,
})
function totals(tasks: TaskView[]) {
  const out = { all: tasks.length, pending: 0, running: 0, failed: 0, done: 0 }
  for (const task of tasks) out[task.displayStatus]++
  return out
}
beforeAll(() => {
  vi.stubGlobal('WebSocket', MockWebSocket)
  if (!HTMLElement.prototype.scrollIntoView) HTMLElement.prototype.scrollIntoView = () => {}
  server.listen({
    onUnhandledFrame({ frame, defaults }) {
      if (frame.protocol !== 'ws') defaults.error()
    },
  })
})
afterAll(() => {
  server.close()
  vi.unstubAllGlobals()
})
beforeEach(() => {
  data = createSnapshot()
  rows = []
  relations = []
  MockWebSocket.instances = []
  localStorage.clear()
  server.use(
    ...appHandlers(data),
    http.get('/api/sessions/:id/tasks', ({ params }) => {
      const tasks = rows.filter((t) => t.sessionId === params.id)
      return HttpResponse.json({ tasks, counts: totals(tasks), total: tasks.length, hasMore: false })
    }),
    http.get('/api/sessions/:id/tasks/graph', ({ params }) => {
      const tasks = rows.filter((t) => t.sessionId === params.id)
      return HttpResponse.json({
        nodes: tasks,
        edges: [],
        layers: tasks.length ? [tasks.map((t) => t.id)] : [],
        total: tasks.length,
      })
    }),
    http.get('/api/sessions/:id/tasks/:taskId', ({ params }) => {
      const task = rows.find((t) => t.sessionId === params.id && t.id === params.taskId)
      return task
        ? HttpResponse.json({
            task,
            steps: [{ id: 'step-a', seq: 1, title: '检查金额', status: 'done', traceCount: 0 }],
            traces: [],
            deliverables: [],
            nextTraceBefore: null,
          })
        : new HttpResponse(null, { status: 404 })
    }),
    http.get('/api/sessions/:id/deliverables', () =>
      HttpResponse.json({ tasks: [], groups: [], total: 0, fileCount: 0, hasMore: false })
    ),
    http.get('/api/sessions/:id/followups', ({ params }) =>
      HttpResponse.json({
        followups: relations.filter((r) => r.sourceSessionId === params.id || r.childSessionId === params.id),
      })
    )
  )
})
afterEach(() => {
  cleanup()
  server.resetHandlers()
})

async function openApp() {
  render(<App />)
  await screen.findByText('主会话消息')
  await waitFor(() => expect(document.querySelector('.session-row[data-session-id="main"]')).toBeInTheDocument())
}
function row(id: string) {
  const element = document.querySelector<HTMLElement>('.session-row[data-session-id="' + id + '"]')
  if (!element) throw new Error('会话缺失 ' + id)
  return element
}
function openSession(id: string) {
  fireEvent.click(row(id))
}
function socket() {
  const s = MockWebSocket.instances.at(-1)
  if (!s) throw new Error('缺少已连接的会话')
  return s
}
function ws(type: string, payload: object) {
  act(() => socket().emit('message', { data: JSON.stringify({ type, data: payload, id: 31 }) }))
}

it('未加载的来源消息从对应上级定位，工作任务可回到同一直属子会话，主会话一直隔离', async () => {
  const source = 'src-older-than-page'
  data.ancestor.main = [
    { id: source, sessionId: 'main', role: 'user', text: '历史凭证 HT-4827', at: at - 1, status: 'done' },
  ]
  rows = [newTask('child')]
  relations = [
    {
      id: 'r',
      sourceSessionId: 'main',
      sourceMessageId: source,
      childSessionId: 'child',
      taskId: 'review',
      status: 'active',
      title: '跟进差额',
      summary: '核查票据',
    },
  ]
  await openApp()
  openSession('child')
  await screen.findByText('子会话消息')
  fireEvent.click(await screen.findByRole('button', { name: '来源消息' }))
  await waitFor(() => expect(row('main')).toHaveAttribute('aria-current', 'page'))
  expect(await screen.findByText('历史凭证 HT-4827')).toBeVisible()
  await waitFor(() => expect(document.activeElement?.getAttribute('data-timeline-message')).toBe(source))
  expect(screen.queryByText('子会话消息')).not.toBeInTheDocument()
  fireEvent.click(await screen.findByRole('button', { name: '跟进任务' }))
  const detail = await screen.findByLabelText('任务详情')
  expect(await within(detail).findByText('检查金额')).toBeVisible()
  expect(row('child')).toHaveAttribute('aria-current', 'page')
  expect(screen.queryByText('历史凭证 HT-4827')).toBeNull()
  fireEvent.click(within(detail).getByRole('button', { name: '关闭任务详情' }))
  openSession('main')
  await screen.findByText('主会话消息')
  expect(screen.getByText('本会话还没有任务。')).toBeVisible()
})

it('来源读取失败或已删除时仍可操作；只在跟进相关会话响应实时通知', async () => {
  await openApp()
  const relation = {
    id: 'r',
    sourceSessionId: 'main',
    sourceMessageId: 'deleted',
    childSessionId: 'child',
    taskId: '',
    status: 'active',
    title: '遗留凭证',
    summary: '查验',
  }
  relations = [relation]
  ws('followup.updated', { sourceSessionId: 'other', childSessionId: 'elsewhere' })
  expect(screen.queryByText('遗留凭证')).toBeNull()
  ws('followup.updated', { sourceSessionId: 'main', childSessionId: 'child' })
  fireEvent.click(await screen.findByRole('button', { name: '来源消息' }))
  expect(await screen.findByText('来源消息已不可用')).toBeVisible()
  data.ancestorStatus.main = 403
  fireEvent.click(screen.getByRole('button', { name: '来源消息' }))
  expect(await screen.findByText(/请求失败（403）/)).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '跟进会话' }))
  expect(await screen.findByText('子会话消息')).toBeVisible()
})

it('审批在消息所属会话发送，确认返回的实际列表控制方案反馈和当前任务面板', async () => {
  const pending: TaskPlan = {
    id: 'p1',
    sessionId: 'child',
    complexity: 'C2',
    status: 'pending',
    childSessionIds: [],
    taskIds: [],
    planSteps: ['核票'],
    taskCount: 1,
    childSessionCount: 0,
    attempt: 0,
    createdAt: Date.now(),
  }
  data.messages.child.push({
    id: 'plan',
    sessionId: 'child',
    role: 'agent',
    text: '请确认',
    category: 'confirmation',
    taskPlan: pending,
    at: at + 2,
    status: 'done',
  })
  const calls: string[] = []
  server.use(
    http.post('/api/sessions/:id/task-plans/:p/confirm', ({ params }) => {
      calls.push(String(params.id))
      pending.status = 'confirmed'
      pending.taskIds = ['review']
      rows = [newTask('child')]
      return HttpResponse.json({ plan: pending, tasks: rows })
    })
  )
  await openApp()
  openSession('child')
  fireEvent.click(await screen.findByRole('button', { name: '确认执行' }))
  expect(await screen.findByText('已确认，已生成 1 个任务，关联 0 个子会话。')).toBeVisible()
  expect(calls).toEqual(['child'])
  await waitFor(() => expect(screen.queryByText('本会话还没有任务。')).toBeNull())
  const rail = document.querySelector<HTMLButtonElement>('.insp-rail button[data-tab="tasks"]')!
  fireEvent.click(rail)
  expect(await screen.findByText('验证价差')).toBeVisible()
  fireEvent.click(screen.getByText('验证价差'))
  expect(await screen.findByText('检查金额')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '关闭任务详情' }))
  fireEvent.click(screen.getByRole('button', { name: '任务图' }))
  expect(await screen.findByRole('dialog', { name: '任务图' })).toBeVisible()
})

it('旧任务投影不会把计划的完成行画成空状态，并允许从概览切到任务明细', async () => {
  rows = [newTask('child')]
  server.use(
    http.get('/api/sessions/:id/spec-projection', ({ params }) => {
      const spec = projection(String(params.id))
      return HttpResponse.json({ ...spec, goal: { text: '保持结构根', achieved: false } })
    })
  )
  await openApp()
  openSession('child')
  expect(await screen.findByText('保持结构根')).toBeVisible()
  fireEvent.click(await screen.findByRole('button', { name: '还有 1 个' }))
  const task = await screen.findByText('验证价差')
  fireEvent.click(task)
  expect(await screen.findByText('检查金额')).toBeVisible()
})

it('首次任务列表为空时，订阅确认补回连接间隙提交的任务和计数，无需重新打开会话', async () => {
  const childReads: number[] = []
  server.use(
    http.get('/api/sessions/:id/tasks', ({ params }) => {
      const tasks = rows.filter((task) => task.sessionId === params.id)
      if (params.id === 'child') childReads.push(tasks.length)
      return HttpResponse.json({ tasks, counts: totals(tasks), total: tasks.length, hasMore: false })
    }),
    http.get('/api/sessions/:id/spec-projection', ({ params }) => {
      const sessionId = String(params.id)
      const spec = projection(sessionId)
      if (rows.some((task) => task.sessionId === sessionId)) {
        return HttpResponse.json({ ...spec, revision: 2, goal: { text: '核对任务已写入的目标', achieved: true } })
      }
      return HttpResponse.json(spec)
    }),
    http.post('/api/sessions/child/tasks', async ({ request: submitted }) => {
      const { title } = await submitted.json() as { title: string }
      rows = [{ ...newTask('child'), title }]
      return HttpResponse.json({ tasks: rows }, { status: 201 })
    }),
  )
  await openApp()
  openSession('child')
  await screen.findByText('子会话消息')
  await screen.findByText('本会话还没有任务。')
  const tab = within(screen.getByLabelText('右栏导航')).getByRole('button', { name: /^任务(?:，|$)/ })
  expect(tab).toHaveAttribute('aria-disabled', 'true')
  expect(childReads).toEqual([0])

  const selected = socket()
  const title = '订阅前提交的独立核对任务'
  const created = await request<{ tasks: TaskView[] }>('/api/sessions/child/tasks', { method: 'POST', body: JSON.stringify({ title }) })
  expect(created.tasks[0]).toMatchObject({ id: 'review', title, status: 'done' })
  expect(tab).toHaveAttribute('aria-disabled', 'true')
  expect(childReads).toEqual([0])
  act(() => selected.emit('message', { data: JSON.stringify({ type: 'subscribed', data: { sessionId: 'child' } }) }))

  await waitFor(() => expect(childReads).toEqual([0, 1]))
  await waitFor(() => expect(tab).not.toHaveAttribute('aria-disabled', 'true'))
  expect(await screen.findByText('核对任务已写入的目标')).toBeVisible()
  fireEvent.click(tab)
  expect(await screen.findByText(title)).toBeVisible()
  expect(screen.getAllByText(title)).toHaveLength(1)
  expect(row('child')).toHaveAttribute('aria-current', 'page')
})

it('首屏投影失败时正常订阅只同步任务列表，用户点击才发第二次投影请求', async () => {
  rows = [{ ...newTask('child'), title: '手动恢复的原会话任务' }]
  const projectionReads: boolean[] = []
  let taskReads = 0
  let clicked = false
  server.use(
    http.get('/api/sessions/child/tasks', () => {
      taskReads++
      return HttpResponse.json({ tasks: rows, counts: totals(rows), total: rows.length, hasMore: false })
    }),
    http.get('/api/sessions/child/spec-projection', ({ request }) => {
      if (new URL(request.url).searchParams.get('taskLimit') !== '3') return HttpResponse.json(projection('child'))
      projectionReads.push(clicked)
      if (!clicked) return new HttpResponse(null, { status: 500 })
      const spec = projection('child')
      const items = rows.map((task) => ({ id: task.id, title: task.title, state: 'done', updatedAt: at }))
      return HttpResponse.json({ ...spec, tasks: { ...spec.tasks, done: { total: items.length, items, hasMore: false } } })
    }),
  )
  await openApp()
  openSession('child')
  const panel = within(screen.getByRole('complementary', { name: '会话右栏' }))
  expect(await panel.findByRole('alert')).toHaveTextContent('500')
  expect(projectionReads).toEqual([false])
  expect(panel.queryByText(rows[0].title)).toBeNull()
  act(() => socket().emit('message', { data: JSON.stringify({ type: 'subscribed', data: { sessionId: 'child' } }) }))
  await waitFor(() => expect(taskReads).toBe(2))
  expect(projectionReads).toEqual([false])
  expect(panel.getByRole('alert')).toHaveTextContent('500')
  expect(panel.queryByText(rows[0].title)).toBeNull()

  clicked = true
  fireEvent.click(panel.getByRole('button', { name: '重试' }))
  expect(await panel.findByText(rows[0].title)).toBeVisible()
  expect(panel.queryByRole('alert')).toBeNull()
  expect(projectionReads).toEqual([false, true])
  expect(row('child')).toHaveAttribute('aria-current', 'page')
})

it('订阅对账领先迟到的空快照时保留新任务，并在切换后忽略旧订阅', async () => {
  let recordFirstRead!: () => void, releaseFirstResponse!: () => void, recordFirstResponse!: () => void
  const firstRead = new Promise<void>((resolve) => { recordFirstRead = resolve })
  const releaseResponse = new Promise<void>((resolve) => { releaseFirstResponse = resolve })
  const firstResponse = new Promise<void>((resolve) => { recordFirstResponse = resolve })
  const observeStale = ({ response }: { response: Response }) => {
    if (response.headers.has('x-test-first-task-list')) recordFirstResponse()
  }
  server.events.on('response:mocked', observeStale)
  let childReads = 0
  let mainReads = 0
  server.use(http.get('/api/sessions/:id/tasks', async ({ params }) => {
    if (params.id === 'child' && ++childReads === 1) {
      recordFirstRead()
      await releaseResponse
      return HttpResponse.json({ tasks: [], counts: totals([]), total: 0, hasMore: false }, { headers: { 'x-test-first-task-list': '1' } })
    }
    if (params.id === 'main') mainReads++
    const tasks = rows.filter((task) => task.sessionId === params.id)
    return HttpResponse.json({ tasks, counts: totals(tasks), total: tasks.length, hasMore: false })
  }))
  try {
    await openApp()
    const old = socket()
    openSession('child')
    await firstRead
    rows = [newTask('child')]
    act(() => {
      old.emit('message', { data: JSON.stringify({ type: 'subscribed', data: { sessionId: 'main' } }) })
      socket().emit('message', { data: JSON.stringify({ type: 'subscribed', data: { sessionId: 'child' } }) })
    })
    const tab = within(screen.getByLabelText('右栏导航')).getByRole('button', { name: /^任务(?:，|$)/ })
    await waitFor(() => expect(childReads).toBe(2))
    await waitFor(() => expect(tab).not.toHaveAttribute('aria-disabled', 'true'))
    fireEvent.click(tab)
    expect(await screen.findByText('验证价差')).toBeVisible()
    await act(async () => { releaseFirstResponse(); await firstResponse })
    expect(screen.getByText('验证价差')).toBeVisible()
    expect(childReads).toBe(2)
    expect(mainReads).toBe(1)
  } finally {
    server.events.removeListener('response:mocked', observeStale)
    releaseFirstResponse()
  }
})

it('切换后晚到的旧 socket、其他会话和旧协议无归属的回复都不能污染当前会话', async () => {
  await openApp()
  const old = socket()
  openSession('child')
  await screen.findByText('子会话消息')
  act(() =>
    old.emit('message', {
      data: JSON.stringify({ type: 'reply.delta', data: { id: 'old', delta: '来源不明的一段' } }),
    })
  )
  ws('reply.delta', { id: 'foreign', sessionId: 'main', delta: '其他会话一段' })
  ws('reply.delta', { id: 'legacy-other', delta: '缺少归属的一段' })
  expect(screen.queryByText(/来源不明|其他会话一段|缺少归属/)).toBeNull()
  ws('reply.delta', { id: 'working', sessionId: 'child', delta: '当前会话正文', seq: 1 })
  expect(await screen.findByText('当前会话正文')).toBeVisible()
  ws('reply.delta', { id: 'working', sessionId: 'child', delta: '重复帧', seq: 1 })
  expect(screen.queryByText(/重复帧/)).toBeNull()
  const original = data.messages.child[0]
  ws('reply.delta', { id: original.id, delta: '·本会话旧格式', seq: 1 })
  expect(await screen.findByText(original.text + '·本会话旧格式')).toBeVisible()
})

it('断点恢复忽略旧任务进度；步骤缺帧会补取打开详情并呈现漏掉的步骤', async () => {
  rows = [{ ...newTask('child'), displayStatus: 'running', status: 'running', progress: 40 }]
  let title = '已载入的第一步',
    reads = 0
  server.use(
    http.get('/api/sessions/:id/tasks/:taskId', () => {
      reads++
      return HttpResponse.json({
        task: rows[0],
        steps: [{ id: 's', seq: 1, status: 'running', traceCount: 0, title }],
        traces: [],
        deliverables: [],
      })
    })
  )
  await openApp()
  openSession('child')
  const rail = document.querySelector<HTMLButtonElement>('.insp-rail button[data-tab="tasks"]')!
  await waitFor(() => expect(rail).not.toHaveAttribute('aria-disabled', 'true'))
  fireEvent.click(rail)
  fireEvent.click(await screen.findByText('验证价差'))
  const detail = await screen.findByLabelText('任务详情')
  expect(await within(detail).findByText(title)).toBeVisible()
  const emit = (eventId: number, type: string, body: Record<string, unknown>) =>
    act(() =>
      socket().emit('message', {
        data: JSON.stringify({ type, id: eventId, data: { sessionId: 'child', id: 'review', ...body } }),
      })
    )
  emit(201, 'task.progress', { progress: 60 })
  await waitFor(() => expect(within(detail).getByText(/进度 60%/)).toBeVisible())
  emit(199, 'task.progress', { progress: 2 })
  expect(within(detail).queryByText(/进度 2%/)).toBeNull()
  emit(202, 'task.step', { stepId: 's', stepSeq: 1, status: 'running' })
  title = '重连后已补齐的步骤'
  emit(205, 'task.step', { stepId: 's', stepSeq: 4, status: 'running' })
  expect(await within(detail).findByText(title)).toBeVisible()
  expect(reads).toBeGreaterThanOrEqual(2)
})

it('在首次详情响应返回前关闭并打开另一任务，旧响应不能覆盖当前详情', async () => {
  rows = [newTask('child'), { ...newTask('child'), id: 'other', title: '第二项明细' }]
  let release!: () => void
  const blocked = new Promise<void>((resolve) => {
    release = resolve
  })
  let started = false
  server.use(
    http.get('/api/sessions/:id/tasks/:taskId', async ({ params }) => {
      const first = params.taskId === 'review'
      if (first) {
        started = true
        await blocked
      }
      return HttpResponse.json({
        task: rows[first ? 0 : 1],
        steps: [{ id: 's', seq: 1, status: 'done', traceCount: 0, title: first ? '旧步骤' : '新步骤' }],
        traces: [],
        deliverables: [],
      })
    })
  )
  await openApp()
  openSession('child')
  const rail = document.querySelector<HTMLButtonElement>('.insp-rail button[data-tab="tasks"]')!
  await waitFor(() => expect(rail).not.toHaveAttribute('aria-disabled', 'true'))
  fireEvent.click(rail)
  fireEvent.click(await screen.findByText('验证价差'))
  await waitFor(() => expect(started).toBe(true))
  fireEvent.click(await screen.findByRole('button', { name: '关闭任务详情' }))
  fireEvent.click(await screen.findByText('第二项明细'))
  expect(await screen.findByText('新步骤')).toBeVisible()
  await act(async () => {
    release()
    await blocked
  })
  expect(screen.queryByText('旧步骤')).toBeNull()
  expect(screen.getByText('新步骤')).toBeVisible()
})

it('轨迹从真实详情入口按 traceBefore 分页并与实时增量合并，出错可重试，界面最多显示 500 条', async () => {
  const task: TaskView = { ...newTask('child'), mode: 'explore', status: 'running', displayStatus: 'running' }
  rows = [task]
  const requests: number[] = []
  let failOnePage = true
  server.use(
    http.get('/api/sessions/:id/tasks/:taskId', ({ request }) => {
      const query = new URL(request.url).searchParams
      const before = Number(query.get('traceBefore') ?? 521)
      const pageSize = Number(query.get('traceLimit'))
      requests.push(before)
      if (before === 321 && failOnePage) {
        failOnePage = false
        return new HttpResponse(null, { status: 503 })
      }
      const first = Math.max(1, before - pageSize)
      const traces = Array.from({ length: before - first }, (_, index) => {
        const seq = first + index
        return { id: 'trace' + seq, seq, at: at + seq, text: '轨迹内容' + seq, category: 'text' }
      })
      return HttpResponse.json({ task, steps: [], traces, tracesHasMore: first > 1, deliverables: [] })
    })
  )
  await openApp()
  openSession('child')
  const taskTab = document.querySelector<HTMLButtonElement>('.insp-rail button[data-tab="tasks"]')!
  await waitFor(() => expect(taskTab).not.toHaveAttribute('aria-disabled', 'true'))
  fireEvent.click(taskTab)
  fireEvent.click(await screen.findByRole('button', { name: /^验证价差/ }))
  const dialog = within(await screen.findByRole('dialog', { name: '任务详情' }))
  expect(await dialog.findByText('轨迹内容520')).toBeVisible()
  expect(dialog.queryByText('轨迹内容320')).toBeNull()
  const earlier = () => dialog.getByRole('button', { name: '加载更早轨迹' })
  fireEvent.click(earlier())
  expect(await dialog.findByRole('alert')).toHaveTextContent('503')
  fireEvent.click(earlier())
  expect(await dialog.findByText('轨迹内容121')).toBeVisible()
  expect(dialog.queryByRole('alert')).toBeNull()
  ws('task.trace', {
    id: task.id,
    sessionId: 'child',
    traceSeq: 521,
    text: '新增轨迹',
    category: 'text',
    at: at + 521,
  })
  expect(await dialog.findByText('新增轨迹')).toBeVisible()
  expect(dialog.getByText('轨迹内容122')).toBeVisible()
  fireEvent.click(earlier())
  expect(await dialog.findByText('已显示最近 500 条，达到上限')).toBeVisible()
  expect(requests).toEqual([521, 321, 321, 121])
  expect(dialog.getAllByRole('listitem')).toHaveLength(500)
  expect(dialog.queryByText('轨迹内容21')).toBeNull()
  expect(dialog.getByText('轨迹内容22')).toBeVisible()
  expect(dialog.queryByRole('button', { name: '加载更早轨迹' })).toBeNull()
})

it('真实执行器发送 taskId 与固定步骤位置 seq，running→done 连续送达，终态对账补回未送达的步骤', async () => {
  rows = [{ ...newTask('child'), status: 'running', displayStatus: 'running', progress: 30, attempt: 1,
    steps: [
      { id: 'one', title: '收集', status: 'done' },
      { id: 'two', title: '核验', status: 'pending' },
      { id: 'three', title: '交付', status: 'pending' },
    ] }]
  const steps = [
    { id: 'one', seq: 1, title: '收集', status: 'done', traceCount: 0 },
    { id: 'two', seq: 2, title: '核验', status: 'pending', traceCount: 0 },
    { id: 'three', seq: 3, title: '交付', status: 'pending', traceCount: 0 },
  ]
  let detailReads = 0
  server.use(
    http.get('/api/sessions/:id/tasks/:taskId', () => {
      detailReads++
      return HttpResponse.json({ task: rows[0], steps, traces: [], deliverables: [] })
    })
  )
  await openApp()
  openSession('child')
  const tab = document.querySelector<HTMLButtonElement>('.insp-rail button[data-tab="tasks"]')!
  await waitFor(() => expect(tab).not.toHaveAttribute('aria-disabled', 'true'))
  fireEvent.click(tab)
  fireEvent.click(await screen.findByText('验证价差'))
  const dialog = within(await screen.findByRole('dialog', { name: '任务详情' }))
  expect(await dialog.findByText(/3 步 · 已完成 1/)).toBeVisible()
  const card = document.querySelector<HTMLElement>('.task-card[data-task-id="review"]')!
  expect(card).toHaveTextContent('已完成 1/3 步')
  const emit = (id: number, type: string, data: object) =>
    act(() => socket().emit('message', { data: JSON.stringify({ id, type, data }) }))
  const taskId = rows[0].id
  emit(100, 'task.step', { taskId, sessionId: 'child', attempt: 1, stepId: 'two', seq: 2, status: 'running', traceCount: 1 })
  const stepButton = dialog.getByRole('button', { name: /核验/ })
  if (stepButton.getAttribute('aria-expanded') === 'false') fireEvent.click(stepButton)
  emit(101, 'task.trace', {
    taskId,
    sessionId: 'child',
    stepId: 'two',
    seq: 4,
    traceId: 'trace-4',
    category: 'text',
    text: '核验中',
    at: at + 1,
  })
  emit(102, 'task.trace', {
    taskId,
    sessionId: 'child',
    stepId: 'two',
    seq: 5,
    traceId: 'trace-5',
    category: 'text',
    text: '核验完成',
    at: at + 2,
  })
  expect(dialog.getByText('核验中')).toBeVisible()
  expect(dialog.getByText('核验完成')).toBeVisible()
  emit(103, 'task.step', {
    taskId,
    sessionId: 'child',
    attempt: 1,
    stepId: 'two',
    seq: 2,
    status: 'done',
    summary: '完成核验',
    traceCount: 2,
  })
  expect(dialog.getByText(/3 步 · 已完成 2/)).toBeVisible()
  expect(card).toHaveTextContent('已完成 2/3 步')
  expect(dialog.getByText('完成核验')).toBeVisible()
  for (const step of steps) step.status = 'done'
  rows[0] = { ...rows[0], status: 'done', displayStatus: 'done', progress: 100, steps: steps.map(({ id, title, status }) => ({ id, title, status })) }
  emit(105, 'task.updated', rows[0])
  expect(card).toHaveTextContent('已完成 3/3 步')
  expect(await dialog.findByText(/3 步 · 已完成 3/)).toBeVisible()
  await waitFor(() => expect(detailReads).toBeGreaterThan(1))
  expect(dialog.getByRole('heading')).toHaveTextContent('验证价差')
})

it('未在右栏分页中的消息任务仍可打开；后来找不到任务时显示错误且可以重试', async () => {
  const late = { ...newTask('child'), id: 'outside', title: '未分页的任务' }
  data.messages.child.push({
    ...data.messages.child[0],
    id: 'card',
    role: 'agent',
    text: '未分页的任务',
    category: 'task',
    taskId: 'outside',
  })
  let restored = false
  server.use(
    http.get('/api/sessions/:id/tasks/outside', () =>
      restored
        ? HttpResponse.json({ task: late, steps: [], traces: [], deliverables: [] })
        : new HttpResponse(null, { status: 404 })
    )
  )
  await openApp()
  openSession('child')
  fireEvent.click(await screen.findByRole('button', { name: '查看任务：未分页的任务' }))
  const dialog = within(await screen.findByRole('dialog', { name: '任务详情' }))
  expect(await dialog.findByRole('alert')).toHaveTextContent('任务不存在')
  restored = true
  fireEvent.click(dialog.getByRole('button', { name: '重试' }))
  expect(await dialog.findByRole('heading', { name: '未分页的任务' })).toBeVisible()
})

it('祖先的批量卡从消息所属会话读任务，500可重试，选择其中一项带到原会话', async () => {
  const source = newTask('main')
  const second = { ...source, id: 'second', title: '核对发票' }
  const calls: string[] = []
  let fail = true
  data.ancestor.main = [
    {
      ...data.messages.main[0],
      id: 'batch-message',
      role: 'agent',
      text: '共二项',
      batchId: 'b',
      taskId: source.id,
      taskCount: 2,
      category: 'task',
    },
  ]
  server.use(
    http.get('/api/sessions/:id/tasks', ({ request, params }) => {
      const batch = new URL(request.url).searchParams.get('batchId')
      if (!batch) return HttpResponse.json({ tasks: [], counts: totals([]), total: 0, hasMore: false })
      calls.push(String(params.id))
      if (fail) return new HttpResponse(null, { status: 500 })
      return HttpResponse.json({
        tasks: [source, second],
        counts: totals([source, second]),
        total: 2,
        hasMore: false,
      })
    }),
    http.get('/api/sessions/:id/tasks/second', ({ params }) =>
      params.id === 'main'
        ? HttpResponse.json({ task: second, steps: [], traces: [], deliverables: [] })
        : new HttpResponse(null, { status: 404 })
    )
  )
  await openApp()
  openSession('child')
  fireEvent.click(await screen.findByRole('button', { name: '显示上级会话：主会话' }))
  const summary = within((await screen.findByRole('button', { name: '已创建 2 个任务' })).closest('article')!)
  expect(await summary.findByRole('alert')).toHaveTextContent('任务加载失败')
  fail = false
  fireEvent.click(summary.getByRole('button', { name: '重试' }))
  const selected = await summary.findByRole('button', { name: '查看任务：核对发票' })
  expect(calls).toEqual(['main', 'main'])
  fireEvent.click(selected)
  expect(await screen.findByRole('heading', { name: '核对发票' })).toBeVisible()
  expect(row('main')).toHaveAttribute('aria-current', 'page')
  expect(calls.every((id) => id === 'main')).toBe(true)
})

it('另一标签停止当前回复后立即清空已撤回内容，其他并发回复继续，晚到旧帧不复活', async () => {
  data.messages.main.push(
    { id: 'part', sessionId: 'main', role: 'agent', text: '撤回的片段', at: at + 1, status: 'streaming' },
    { id: 'keep', sessionId: 'main', role: 'agent', text: '继续中的片段', at: at + 2, status: 'streaming' }
  )
  await openApp()
  ws('reply.retracted', { id: 'part', sessionId: 'child' })
  expect(screen.getByText('撤回的片段')).toBeVisible()
  ws('reply.retracted', { id: 'part', sessionId: 'main' })
  ws('reply.delta', { id: 'part', sessionId: 'main', delta: '旧片段', seq: 123 })
  ws('reply.delta', { id: 'keep', sessionId: 'main', delta: '仍在继续', seq: 124 })
  expect(screen.getByText('回复已停止。')).toBeVisible()
  expect(screen.queryByText(/撤回的片段|旧片段/)).toBeNull()
  expect(screen.getByText(/继续中的片段仍在继续/)).toBeVisible()
})

it('子会话按层读取祖先，413允许重试、403不泄露内容、空祖先仍可继续读取下一层', async () => {
  data.ancestorStatus.child = 413
  data.ancestor.child = []
  data.ancestor.main = []
  await openApp()
  openSession('grand')
  const showChild = await screen.findByRole('button', { name: '显示上级会话：子会话' })
  fireEvent.click(showChild)
  expect(await screen.findByText('消息过多，暂不能完整加载')).toBeVisible()
  data.ancestorStatus.child = 403
  fireEvent.click(showChild)
  expect(await screen.findByText('无权读取该上级会话')).toBeVisible()
  expect(screen.queryByText('子会话消息')).toBeNull()
  delete data.ancestorStatus.child
  fireEvent.click(showChild)
  const showRoot = await screen.findByRole('button', { name: '显示上级会话：主会话' })
  fireEvent.click(showRoot)
  await waitFor(() => expect(screen.queryByRole('button', { name: /显示上级会话：/ })).toBeNull())
  expect(screen.getByText('孙会话消息')).toBeVisible()
  expect(screen.queryByText('主会话消息')).toBeNull()
})

it('任务列表分页对重叠条目去重，切换失败筛选仅显示服务端结果，失败后重试请求当前筛选', async () => {
  const done = newTask('child')
  const failed: TaskView = {
    ...done,
    id: 'tax',
    title: '检查税单',
    status: 'failed',
    displayStatus: 'failed',
    failReason: '凭证不全',
  }
  const calls: Array<[string | null, string | null]> = []
  let denyFilter = true
  const counts = totals([done, failed])
  server.use(
    http.get('/api/sessions/child/tasks', ({ request }) => {
      const params = new URL(request.url).searchParams
      const before = params.get('before'),
        filter = params.get('status')
      calls.push([before, filter])
      if (filter === 'failed' && denyFilter) return new HttpResponse(null, { status: 503 })
      const items = filter === 'failed' ? [failed] : before ? [done, failed] : [done]
      return HttpResponse.json({
        tasks: items,
        counts,
        total: filter ? 1 : 2,
        nextBefore: before || filter ? null : 'next',
        hasMore: !before && !filter,
      })
    })
  )
  await openApp()
  openSession('child')
  const tab = document.querySelector<HTMLButtonElement>('.insp-rail button[data-tab="tasks"]')!
  await waitFor(() => expect(tab).not.toHaveAttribute('aria-disabled', 'true'))
  fireEvent.click(tab)
  fireEvent.click(await screen.findByRole('button', { name: '加载更多' }))
  expect(await screen.findByText('检查税单')).toBeVisible()
  expect(document.querySelectorAll('.task-card')).toHaveLength(2)
  expect(screen.queryByRole('button', { name: '加载更多' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: '失败 1' }))
  expect(await screen.findByText('任务加载失败')).toBeVisible()
  denyFilter = false
  fireEvent.click(within(screen.getByRole('alert')).getByRole('button', { name: '重试' }))
  expect(await screen.findByText('凭证不全')).toBeVisible()
  expect(screen.queryByText('验证价差')).toBeNull()
  expect(calls).toContainEqual(['next', null])
  expect(calls.at(-1)).toEqual([null, 'failed'])
})

it('用户在侧栏置顶与归档失败后仍使用同一会话，可恢复后提交原卡而不重写系统消息', async () => {
  data.messages.child.push({
    id: 'request',
    sessionId: 'child',
    role: 'agent',
    at: at + 5,
    status: 'done',
    text: '补齐数据',
    cards: [
      {
        id: 'expense',
        sessionId: 'child',
        messageId: 'request',
        version: 1,
        status: 'active',
        schema: {
          title: '申请',
          blocks: [
            {
              id: 'a',
              type: 'form',
              props: { fields: [{ name: 'reason', kind: 'text', label: '理由' }] },
              actions: [{ id: 'approve', label: '确认' }],
            },
          ],
        },
      },
    ],
  })
  await openApp()
  openSession('child')
  const menu = () => fireEvent.click(within(row('child')).getByRole('button', { name: '会话操作' }))
  data.pinFail = true
  menu()
  fireEvent.click(screen.getByRole('button', { name: '置顶' }))
  await waitFor(() => expect(data.pinCalls).toEqual(['pin:child']))
  data.pinFail = false
  menu()
  fireEvent.click(screen.getByRole('button', { name: '置顶' }))
  await waitFor(() => expect(data.tree[0].children?.[0].pinned).toBe(true))
  data.archiveFail = true
  menu()
  fireEvent.click(screen.getByRole('button', { name: '归档' }))
  await waitFor(() => expect(data.archiveCalls).toEqual(['archive:child']))
  expect(screen.getByRole('textbox', { name: '消息输入框' })).toBeEnabled()
  fireEvent.click(screen.getByRole('button', { name: '显示归档' }))
  data.archiveFail = false
  menu()
  fireEvent.click(screen.getByRole('button', { name: '归档' }))
  await waitFor(() => expect(screen.getByRole('textbox', { name: '消息输入框' })).toBeDisabled())
  expect(screen.getByLabelText('理由')).toBeDisabled()
  menu()
  fireEvent.click(screen.getByRole('button', { name: '恢复' }))
  await waitFor(() => expect(screen.getByLabelText('理由')).toBeEnabled())
  const form = within(screen.getByText('申请').closest('[data-kind="card"]')!)
  fireEvent.change(form.getByLabelText('理由'), { target: { value: '交通票款' } })
  data.cardFail = true
  fireEvent.click(form.getByRole('button', { name: '确认' }))
  expect(await form.findByRole('alert')).toHaveTextContent('500')
  expect(form.getByLabelText('理由')).toHaveValue('交通票款')
  data.cardFail = false
  fireEvent.click(form.getByRole('button', { name: '重试' }))
  await waitFor(() => expect(data.cardActionBodies).toHaveLength(2))
  expect(data.cardActionBodies[1]).toEqual({
    cardId: 'expense',
    actionId: 'approve',
    payload: { reason: '交通票款' },
  })
  expect(data.chatBodies).toHaveLength(0)
})

it('左栏标题搜索在服务失败后可重试并清空，跨会话正文搜索从未调用', async () => {
  await openApp()
  const search = screen.getByRole('textbox', { name: '搜索会话' })
  data.searchFail = true
  fireEvent.change(search, { target: { value: '孙会话' } })
  const alert = await screen.findByText('搜索失败，请重试')
  expect(screen.queryByText('没有匹配的会话')).toBeNull()
  data.searchFail = false
  fireEvent.click(within(alert.closest('[role="alert"]')!).getByRole('button', { name: '重试' }))
  await waitFor(() => expect(document.querySelectorAll('.session-row')).toHaveLength(1))
  expect(row('grand')).toHaveTextContent('孙会话')
  fireEvent.change(search, { target: { value: '' } })
  await waitFor(() => expect(document.querySelectorAll('.session-row')).toHaveLength(3))
  expect(data.titleQueries).toEqual(['孙会话', '孙会话'])
  expect(data.searchQueries).toEqual([])
})

it('上级历史读取期间来回切会话，晚到的旧读取不带回历史，也不清掉新的会话内容', async () => {
  let release!: () => void, entered!: () => void, replied!: () => void
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  const began = new Promise<void>((resolve) => {
    entered = resolve
  })
  const completed = new Promise<void>((resolve) => {
    replied = resolve
  })
  const onResponse = ({ request }: { request: Request }) => {
    if (new URL(request.url).pathname === '/api/sessions/child/messages') replied()
  }
  server.events.on('response:mocked', onResponse)
  server.use(
    http.get('/api/sessions/child/messages', async () => {
      entered()
      await pending
      return HttpResponse.json({
        messages: [
          { id: 'old', sessionId: 'child', role: 'user', text: '旧标签借阅内容', at: at + 5, status: 'done' },
        ],
      })
    })
  )
  try {
    await openApp()
    openSession('grand')
    fireEvent.click(await screen.findByRole('button', { name: '显示上级会话：子会话' }))
    await began
    openSession('main')
    await screen.findByText('主会话消息')
    openSession('grand')
    await screen.findByText('孙会话消息')
    await act(async () => {
      release()
      await completed
    })
    expect(screen.queryByText('旧标签借阅内容')).toBeNull()
    expect(screen.getByRole('button', { name: '显示上级会话：子会话' })).toBeEnabled()
    expect(row('grand')).toHaveAttribute('aria-current', 'page')
  } finally {
    release()
    server.events.removeListener('response:mocked', onResponse)
  }
})

it('空的工作会话可直接借阅父历史，全程不发送本地消息', async () => {
  data.messages.grand = []
  await openApp()
  openSession('grand')
  expect(await screen.findByText('开始和司墨对话')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '显示上级会话：子会话' }))
  expect(await screen.findByText('子会话消息')).toBeVisible()
  expect(screen.queryByText('开始和司墨对话')).toBeNull()
  expect(row('grand')).toHaveAttribute('aria-current', 'page')
  expect(data.chatBodies).toEqual([])
  expect(data.messages.grand).toEqual([])
})

it('时间轴为普通消息和任务卡片分别定位到同一个真实消息 ID', async () => {
  data.messages.child = [
    {
      id: 'task-message',
      sessionId: 'child',
      sessionTitle: '核账',
      role: 'agent',
      at: at + 1,
      status: 'done',
      text: '原始核账事项',
      category: 'task',
      taskId: 'outside',
    },
    {
      id: 'ordinary',
      sessionId: 'child',
      sessionTitle: '核账',
      role: 'user',
      at: at + 2,
      status: 'done',
      text: '普通补充',
    },
  ]
  const scrolled = vi.spyOn(HTMLElement.prototype, 'scrollIntoView')
  try {
    await openApp()
    openSession('child')
    await screen.findByText('普通补充')
    const rail = within(screen.getByRole('navigation', { name: '消息时间轴' }))
    const steps = rail.getAllByRole('button')
    expect(steps).toHaveLength(2)
    fireEvent.click(steps[0])
    expect((scrolled.mock.contexts.at(-1) as HTMLElement)?.dataset.timelineMessage).toBe('task-message')
    fireEvent.click(steps[1])
    expect((scrolled.mock.contexts.at(-1) as HTMLElement)?.dataset.timelineMessage).toBe('ordinary')
  } finally {
    scrolled.mockRestore()
  }
})

it('从已归档源借阅结构化回执，保留正文标记、代码和带对齐的表格，卡片只读，时间轴键盘跨级导航', async () => {
  data.tree[0].children![0].archived = 1
  data.ancestor.child = [
    {
      id: 'receipt',
      sessionId: 'child',
      sessionTitle: '子会话',
      role: 'agent',
      category: 'delivery',
      at: at - 1,
      status: 'done',
      text: [
        '**审核通过**，_已按时_；~~原金额~~。',
        '[详情](https://example.org/ref(1))。金额为 `**500**`。',
        '| 月份 | 金额 |',
        '| :-- | --: |',
        '| 甲\\|乙 | 500 |',
        '',
        '```text',
        '**原样凭证**',
        '```',
      ].join('\n'),
      cards: [
        {
          id: 'read-only',
          messageId: 'receipt',
          sessionId: 'child',
          version: 3,
          status: 'active',
          schema: {
            title: '原始确认单',
            blocks: [
              {
                id: 'form',
                type: 'form',
                props: { fields: [{ kind: 'text', name: 'code', label: '参考号' }] },
                actions: [{ id: 'accept', label: '确认' }],
              },
            ],
          },
        },
      ],
    },
  ]
  // The archived parent is filtered out of the sidebar, so resume directly in its accessible child.
  localStorage.setItem('simo.active-session', 'grand')
  render(<App />)
  await screen.findByText('孙会话消息')
  fireEvent.click(await screen.findByRole('button', { name: '显示上级会话：子会话' }))
  expect(await screen.findByText('审核通过')).toHaveProperty('tagName', 'STRONG')
  expect(screen.getByText('已按时')).toHaveProperty('tagName', 'EM')
  expect(screen.getByText('原金额')).toHaveProperty('tagName', 'DEL')
  expect(screen.getByText('**原样凭证**').parentElement?.tagName).toBe('PRE')
  expect(screen.getByRole('link', { name: '详情' })).toHaveAttribute('href', 'https://example.org/ref(1)')
  expect(within(screen.getByRole('table')).getByRole('cell', { name: '甲|乙' })).toBeVisible()
  expect(screen.getByRole('columnheader', { name: '金额' })).toHaveStyle({ textAlign: 'right' })
  expect(screen.getByRole('textbox', { name: '参考号' })).toBeDisabled()
  expect(screen.getByRole('button', { name: '确认' })).toBeDisabled()
  const tracks = within(screen.getByRole('navigation', { name: '消息时间轴' })).getAllByRole('button')
  act(() => tracks[0].focus())
  expect(screen.getByRole('tooltip')).toHaveTextContent('审核通过')
  fireEvent.keyDown(tracks[0], { key: 'End' })
  expect(tracks[1]).toHaveFocus()
  expect(screen.getByRole('tooltip')).toHaveTextContent('孙会话消息')
  fireEvent.keyDown(tracks[1], { key: 'Home' })
  expect(tracks[0]).toHaveFocus()
  fireEvent.keyDown(tracks[0], { key: 'Escape' })
  expect(screen.queryByRole('tooltip')).toBeNull()
  expect(data.cardActionBodies).toEqual([])
})

it('列表与任务图展示同一组24个节点和失败依赖，点击图节点遮罩退出并进入对应详情', async () => {
  rows = Array.from({ length: 24 }, (_, i) => ({ ...newTask('child'), id: 't' + i, title: '核对节点' + i }))
  rows[0] = { ...rows[0], status: 'failed', displayStatus: 'failed', failReason: '前置未完成' }
  const beforeCalls: string[] = []
  server.use(
    http.get('/api/sessions/child/tasks/:taskId', ({ params }) => {
      if (params.taskId === 'graph')
        return HttpResponse.json({
          nodes: rows,
          edges: [
            { from: 't0', to: 't1' },
            { from: 't1', to: 't2' },
          ],
          layers: [
            { index: 0, nodeIds: rows.slice(0, 5).map((n) => n.id) },
            { index: 1, nodeIds: rows.slice(5).map((n) => n.id) },
          ],
          total: rows.length,
        })
      beforeCalls.push(String(params.taskId))
      return HttpResponse.json({
        task: rows.find((r) => r.id === params.taskId),
        steps: [],
        traces: [],
        deliverables: [],
      })
    })
  )
  await openApp()
  openSession('child')
  const launch = await screen.findByRole('button', { name: '任务图' })
  await waitFor(() => expect(launch).toHaveAttribute('aria-disabled', 'false'))
  fireEvent.click(launch)
  const graph = within(await screen.findByRole('dialog', { name: '任务图' }))
  const selected = await graph.findByText('核对节点23')
  expect(document.querySelectorAll('.task-graph-node')).toHaveLength(24)
  expect(document.querySelector('.task-graph-edge[data-from="t0"]')).toHaveAttribute('data-style', 'dashed')
  expect(document.querySelector('.task-graph-edge[data-from="t1"]')).toHaveAttribute('data-style', 'solid')
  fireEvent.click(selected)
  expect(await screen.findByRole('heading', { name: '核对节点23' })).toBeVisible()
  expect(screen.queryByRole('dialog', { name: '任务图' })).toBeNull()
  await waitFor(() => expect(beforeCalls).toEqual(['t23']))
})

it('公开交付物从真实分组入口展示文件数，点击回原任务并请求下载已记录的地址', async () => {
  const file = {
    id: 'f',
    name: '审核表.csv',
    size: 30,
    createdAt: at,
    typeBadge: 'sheet',
    mime: 'text/csv',
    downloadUrl: '/api/files/f/download',
  }
  rows = [newTask('child')]
  server.use(
    http.get('/api/sessions/child/deliverables', () =>
      HttpResponse.json({
        groups: [{ taskId: 'review', taskTitle: '验证价差', taskStatus: 'done', files: [file] }],
        total: 1,
        fileCount: 1,
        hasMore: false,
      })
    )
  )
  const open = vi.spyOn(window, 'open').mockReturnValue(null)
  try {
    await openApp()
    openSession('child')
    const tab = document.querySelector<HTMLButtonElement>('.insp-rail button[data-tab="deliverables"]')!
    fireEvent.click(tab)
    expect(await screen.findByText('共 1 个任务 · 1 个文件')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: '下载 审核表.csv' }))
    expect(open).toHaveBeenCalledWith('/api/files/f/download', '_blank', 'noopener')
    fireEvent.click(screen.getByRole('button', { name: '验证价差' }))
    expect(await screen.findByRole('heading', { name: '验证价差' })).toBeVisible()
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.queryByRole('dialog', { name: '任务详情' })).toBeNull()
  } finally {
    open.mockRestore()
  }
})

it('概览保持两条；任务页按执行状态展示三行，补取 500 保留3/6、3/4，重试后能定位准确原消息', async () => {
  const spec = projection('main')
  const groups = { done: 6, pending: 4, running: 1 } as const
  rows = Object.entries(groups).flatMap(([state, count]) =>
    Array.from({ length: count }, (_, i) => ({
      ...newTask('main'),
      id: state + i,
      title: state + '采购' + i,
      status: state,
      displayStatus: state as TaskView['displayStatus'],
    }))
  )
  const requests: number[] = []
  let fail = true
  server.use(
    http.get('/api/sessions/main/spec-projection', ({ request }) => {
      const limit = Number(new URL(request.url).searchParams.get('taskLimit'))
      requests.push(limit)
      if (limit === 50 && fail) return HttpResponse.json({ error: { message: '离线核对失败' } }, { status: 500 })
      const tasks = Object.fromEntries(
        Object.entries(groups).map(([state, total]) => [
          state,
          {
            total,
            hasMore: total > limit,
            items: rows
              .filter((t) => t.status === state)
              .slice(0, limit)
              .map((t) => ({ id: t.id, title: t.title, state, updatedAt: at, messageId: 'main-1' })),
          },
        ])
      )
      return HttpResponse.json({ ...spec, tasks })
    })
  )
  await openApp()
  const overview = document.querySelector('.insp-block[data-block="tasks"]') as HTMLElement
  await within(overview).findByRole('button', { name: '还有 9 个' })
  expect(overview.querySelectorAll('.exec-row')).toHaveLength(2)
  fireEvent.click(within(overview).getByRole('button', { name: '还有 9 个' }))
  expect(await screen.findByRole('list')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: '按执行状态分组' }))
  const panel = screen.getByRole('region', { name: '按执行状态分组' })
  const group = (name: RegExp) => within(panel).getByRole('button', { name }).parentElement!
  const done = group(/已完成.*3\/6/)
  const pending = group(/未开始.*3\/4/)
  expect(done.querySelectorAll('.task-row')).toHaveLength(3)
  fireEvent.click(within(done).getByRole('button', { name: /已完成/ }))
  await within(done).findByRole('alert')
  expect(done.querySelectorAll('.task-row')).toHaveLength(3)
  expect(pending.querySelectorAll('.task-row')).toHaveLength(3)
  fail = false
  fireEvent.click(within(done).getByRole('button', { name: '重试' }))
  await within(done).findByRole('button', { name: /已完成.*6\/6/ })
  fireEvent.click(within(pending).getByRole('button', { name: /未开始/ }))
  expect(within(pending).getByRole('button', { name: /未开始.*4\/4/ })).toBeVisible()
  expect(requests.filter((n) => n === 50)).toHaveLength(2)
  expect(within(panel).queryByRole('button', { name: /取消任务|重试任务|提交/ })).toBeNull()
  fireEvent.click(within(done).getByText('done采购5'))
  expect(document.activeElement).toHaveAttribute('data-timeline-message', 'main-1')
  fireEvent.click(screen.getByRole('button', { name: '返回任务列表' }))
  expect(document.querySelectorAll('#task-list .task-card')).toHaveLength(11)
})

it('后台订阅对账收到完整三条后，用户补取 500 仍保留原组重试入口', async () => {
  rows = Array.from({ length: 6 }, (_, index) => ({ ...newTask('main'), id: `audit-${index}`, title: `账目核对 ${index}` }))
  const reads: number[] = []
  let failExpansion = true
  server.use(http.get('/api/sessions/main/spec-projection', ({ request }) => {
    const limit = Number(new URL(request.url).searchParams.get('taskLimit'))
    reads.push(limit)
    if (limit === 50 && failExpansion) return new HttpResponse(null, { status: 500 })
    const spec = projection('main')
    const background = limit === 3 && reads.filter((read) => read === 3).length > 1
    const items = rows.slice(0, limit).map((task, index) => ({
      id: task.id, title: background && index === 0 ? '后台已校对首条账目' : task.title, state: 'done', updatedAt: at,
    }))
    return HttpResponse.json({ ...spec, tasks: { ...spec.tasks, done: { total: rows.length, items, hasMore: items.length < rows.length } } })
  }))

  await openApp()
  await screen.findByText('账目核对 0')
  fireEvent.click(document.querySelector('.insp-rail [data-tab="tasks"]')!)
  fireEvent.click(screen.getByRole('button', { name: '按执行状态分组' }))
  const section = within(screen.getByRole('region', { name: '按执行状态分组' }))
  const heading = section.getByRole('button', { name: /已完成.*3\/6/ })
  const done = within(heading.parentElement!)
  fireEvent.click(heading)
  expect(await done.findByRole('alert')).toHaveTextContent('500')
  act(() => socket().emit('message', { data: JSON.stringify({ type: 'subscribed', data: { sessionId: 'main' } }) }))
  expect(await done.findByText('后台已校对首条账目')).toBeVisible()
  expect(done.getByRole('alert')).toHaveTextContent('500')
  expect(done.getByRole('button', { name: /已完成.*3\/6/ })).toHaveAttribute('aria-expanded', 'true')
  expect(done.queryByText('账目核对 5')).toBeNull()

  failExpansion = false
  fireEvent.click(done.getByRole('button', { name: '重试' }))
  expect(await done.findByRole('button', { name: /已完成.*6\/6/ })).toBeVisible()
  expect(done.queryByRole('alert')).toBeNull()
  expect(done.getByText('账目核对 5')).toBeVisible()
  expect(reads.filter((limit) => limit !== 1)).toEqual([3, 50, 3, 50])
})

it('标题查询保留命中集合，读点随进入会话与实时树变化，迟到的旧查询不能复活读点', async () => {
  const child = data.tree[0].children![0]
  child.hasUnread = true
  server.use(http.get('/api/sessions', () => HttpResponse.json({ sessions: [{ ...child, hasUnread: true }] })))
  await openApp()
  fireEvent.change(screen.getByRole('textbox', { name: '搜索会话' }), { target: { value: '子' } })
  await waitFor(() => expect(document.querySelectorAll('.session-row')).toHaveLength(1))
  expect(within(row('child')).getByLabelText('未读')).toBeVisible()
  openSession('child')
  await waitFor(() => expect(within(row('child')).queryByLabelText('未读')).toBeNull())
  fireEvent.change(screen.getByRole('textbox', { name: '搜索会话' }), { target: { value: '子会' } })
  await waitFor(() => expect(screen.queryByText('搜索中…')).toBeNull())
  expect(within(row('child')).queryByLabelText('未读')).toBeNull()
  expect(row('child')).toHaveAttribute('aria-current', 'page')
})

it('本会话任务列表取消和重试发送 scoped 命令；失败能重试，已完成仅有查看入口', async () => {
  const id = 'review'
  rows = [{ ...newTask('main'), status: 'running', displayStatus: 'running' }]
  const calls: string[] = []
  let failCancel = true
  server.use(
    http.post('/api/sessions/main/tasks/review/:action', ({ params }) => {
      const action = String(params.action)
      calls.push(action)
      if (failCancel) return HttpResponse.json({ error: { message: '请重新核对' } }, { status: 503 })
      const status = action === 'cancel' ? 'cancelled' : 'done'
      rows = [{ ...rows[0], status, displayStatus: action === 'cancel' ? 'failed' : 'done' }]
      return HttpResponse.json({ ok: true, task: rows[0] })
    })
  )
  await openApp()
  const rail = document.querySelector<HTMLButtonElement>('.insp-rail button[data-tab="tasks"]')!
  await waitFor(() => expect(rail).not.toHaveAttribute('aria-disabled', 'true'))
  fireEvent.click(rail)
  const cancel = await screen.findByRole('button', { name: '取消任务：验证价差' })
  fireEvent.click(cancel)
  expect(await screen.findByRole('alert')).toHaveTextContent('503')
  expect(document.querySelector('#task-list .task-card')).toHaveAttribute('data-task-id', id)
  failCancel = false
  fireEvent.click(cancel)
  const retry = await screen.findByRole('button', { name: '重试任务：验证价差' })
  fireEvent.click(retry)
  await waitFor(() =>
    expect(document.querySelector('#task-list .task-card')).toHaveAttribute('data-status', 'done')
  )
  expect(screen.queryByRole('button', { name: /取消任务：|重试任务：/ })).toBeNull()
  expect(calls).toEqual(['cancel', 'cancel', 'retry'])
})

it('实际输入框的失败发送保留文本；重发沿用同一操作键且刷新只出现一行，下一次同文是新操作', async () => {
  await openApp()
  const input = screen.getByRole('textbox', { name: '消息输入框' })
  const send = screen.getByRole('button', { name: '发送' })
  const text = '回执与图纸已签收'
  data.chatFail = true
  fireEvent.change(input, { target: { value: text } })
  fireEvent.click(send)
  await waitFor(() => expect(data.chatBodies).toHaveLength(1))
  await screen.findAllByText(/请求失败（500）/)
  expect(input).toHaveValue(text)
  data.chatFail = false
  fireEvent.click(send)
  expect(await screen.findByText(text, { selector: '.msg-text p' })).toBeVisible()
  expect(input).toHaveValue('')
  fireEvent.change(input, { target: { value: text } })
  fireEvent.click(send)
  await waitFor(() => expect(screen.getAllByText(text, { selector: '.msg-text p' })).toHaveLength(2))
  const [first, retry, next] = data.chatBodies
  expect(first.clientMutationId).toBeTruthy()
  expect(retry.clientMutationId).toBe(first.clientMutationId)
  expect(next.clientMutationId).not.toBe(first.clientMutationId)
})

it('服务端返回空树时清空已选会话、图和消息，右栏不再显示上一会话的任务', async () => {
  await openApp()
  data.tree = []
  ws('session_read', { sessionId: 'main' })
  await waitFor(() => expect(document.querySelector('.session-row.is-active')).toBeNull())
  expect(screen.queryByText('主会话消息')).toBeNull()
  expect(screen.getByRole('textbox', { name: '消息输入框' })).toBeDisabled()
  expect(screen.getByLabelText('会话右栏')).not.toHaveAttribute('data-session')
})

it('原生同源广播驱动 App 切换后按祖先所属域取数，重复和较旧选择不会倒退', async () => {
  const previous = globalThis.BroadcastChannel
  Object.defineProperty(globalThis, 'BroadcastChannel', {
    configurable: true,
    writable: true,
    value: NativeChannel,
  })
  const remote = new NativeChannel('simo.tab-sync.v1')
  const at = Date.now() + 10000
  const active = (sessionId: string, time: number) => ({
    type: 'active_session_changed',
    tabId: 'peer',
    opId: 'move-' + time,
    at: time,
    sessionId,
  })
  const ancestor = (chain: string[]) => ({
    type: 'ancestor_chain_changed',
    tabId: 'peer',
    opId: 'chain' + chain.join('-'),
    at,
    sessionId: 'child',
    chain,
  })
  try {
    await openApp()
    remote.postMessage(active('child', at))
    expect(await screen.findByText('子会话消息')).toBeVisible()
    expect(screen.queryByText('主会话消息')).toBeNull()
    remote.postMessage(active('main', at - 1))
    remote.postMessage(active('child', at))
    remote.postMessage(ancestor(['main']))
    expect(await screen.findByText('主会话消息')).toBeVisible()
    remote.postMessage(ancestor(['main']))
    expect(screen.getAllByText('主会话消息')).toHaveLength(1)
    remote.postMessage(ancestor([]))
    await waitFor(() => expect(screen.queryByText('主会话消息')).toBeNull())
    expect(row('child')).toHaveAttribute('aria-current', 'page')
    expect(screen.getByText('子会话消息')).toBeVisible()
  } finally {
    remote.close()
    Object.defineProperty(globalThis, 'BroadcastChannel', { configurable: true, writable: true, value: previous })
  }
})

it('当前会话执行组超过50时默认仅显示3项；显式分页最多显示50项并可重试和往返', async () => {
  const id = (n: number) => String(n).padStart(4, '0')
  const all = Array.from({ length: 113 }, (_, i) => ({
    id: id(i + 1),
    title: '监测项 ' + id(i + 1),
    state: 'done',
    updatedAt: at,
    messageId: 'main-1',
  }))
  rows = all.map((row) => ({ ...newTask('main'), id: row.id, title: row.title }))
  let fail = true
  const cursors: string[] = []
  server.use(
    http.get('/api/sessions/main/spec-projection', ({ request }) => {
      const limit = Number(new URL(request.url).searchParams.get('taskLimit'))
      const initial = projection('main')
      return HttpResponse.json({
        ...initial,
        tasks: { ...initial.tasks, done: { items: all.slice(0, limit), total: 113, hasMore: true } },
      })
    }),
    http.get('/api/sessions/main/spec-projection/tasks/done', ({ request }) => {
      const after = new URL(request.url).searchParams.get('after')!
      cursors.push(after)
      if (after === '0100' && fail) return new HttpResponse(null, { status: 503 })
      return HttpResponse.json({
        items: all.slice(Number(after), Number(after) + 50),
        nextAfter: after === '0050' ? '0100' : '',
      })
    })
  )
  await openApp()
  await screen.findByRole('button', { name: '还有 111 个' })
  fireEvent.click(document.querySelector('.insp-rail [data-tab="tasks"]')!)
  fireEvent.click(screen.getByRole('button', { name: '按执行状态分组' }))
  const first = screen.getByRole('button', { name: /已完成.*3\/113/ })
  const group = first.parentElement!
  fireEvent.click(first)
  const next = () => within(group).getByRole('button', { name: '下一页' })
  expect(await within(group).findByRole('button', { name: /已完成.*50\/113/ })).toBeVisible()
  expect(group.querySelectorAll('.task-row')).toHaveLength(50)
  expect(next()).toBeEnabled()
  fireEvent.click(next())
  await within(group).findByText('监测项 0051')
  expect(cursors).toEqual(['0050'])
  expect(group.querySelectorAll('.task-row')).toHaveLength(50)
  fireEvent.click(next())
  await within(group).findByRole('alert')
  expect(within(group).getByRole('button', { name: /已完成.*50\/113/ })).toBeVisible()
  expect(group.querySelectorAll('.task-row')).toHaveLength(50)
  fail = false
  fireEvent.click(within(group).getByRole('button', { name: '重试' }))
  await within(group).findByText('监测项 0113')
  expect(within(group).getByRole('button', { name: '上一页' })).toBeEnabled()
  expect(group.querySelectorAll('.task-row')).toHaveLength(13)
  expect(cursors).toEqual(['0050', '0100', '0100'])
  fireEvent.click(within(group).getByRole('button', { name: '上一页' }))
  await within(group).findByText('监测项 0051')
  expect(group.querySelectorAll('.task-row')).toHaveLength(50)
  fireEvent.click(within(group).getByRole('button', { name: '下一页' }))
  await within(group).findByText('监测项 0113')
  const complete = within(group).getByRole('button', { name: /已完成.*13\/113/ })
  fireEvent.click(complete)
  expect(group.querySelectorAll('.task-row')).toHaveLength(3)
  fireEvent.click(first)
  expect(group.querySelectorAll('.task-row')).toHaveLength(50)
  fireEvent.click(within(group).getByRole('button', { name: '下一页' }))
  await within(group).findByText('监测项 0051')
  expect(group.querySelectorAll('.task-row')).toHaveLength(50)
  expect(cursors).toHaveLength(3)
})

it('当前会话的回合结束和停止合并静默刷新投影，保留50条展开上限，其他会话的结束帧不触发读取', async () => {
  rows = Array.from({ length: 5 }, (_, i) => ({ ...newTask('main'), id: 'pre' + i, title: '任务' + i }))
  const limits: number[] = []
  let revision = 1
  server.use(
    http.get('/api/sessions/main/spec-projection', ({ request }) => {
      const spec = projection('main')
      const limit = Number(new URL(request.url).searchParams.get('taskLimit'))
      limits.push(limit)
      spec.revision = revision
      spec.tasks.done = {
        total: 5,
        items: rows.slice(0, limit).map((t) => ({ ...t, state: 'done' })),
        hasMore: limit < 5,
      }
      return HttpResponse.json(spec)
    })
  )
  await openApp()
  await screen.findByText('rev 1')
  fireEvent.click(document.querySelector('.insp-rail button[data-tab="tasks"]')!)
  fireEvent.click(screen.getByRole('button', { name: '按执行状态分组' }))
  fireEvent.click(screen.getByRole('button', { name: /已完成.*3\/5/ }))
  await screen.findByRole('button', { name: /已完成.*5\/5/ })
  fireEvent.click(document.querySelector('.insp-rail button[data-tab="overview"]')!)
  limits.length = 0
  revision = 3
  ws('reply.done', { id: 'return1', sessionId: 'main' })
  ws('message.done', { id: 'return1', sessionId: 'main' })
  ws('reply.retracted', { id: 'return2', sessionId: 'main' })
  expect(await screen.findByText('rev 3')).toBeVisible()
  expect(limits).toEqual([50])
  revision = 4
  ws('reply.done', { id: 'another', sessionId: 'child' })
  ws('reply.delta', { id: 'return3', sessionId: 'main', delta: '普通流片段', seq: 1 })
  await new Promise((resolve) => setTimeout(resolve, 350))
  expect(limits).toEqual([50])
  expect(screen.getByText('rev 3')).toBeVisible()
})

it.each([true, false])(
  '助手增量抢先到达后，权威整页仍恢复同毫秒用户与两条助手的入库次序（带 sequence=%s）',
  async (modern) => {
    await openApp()
    const clock = at + 100
    const user = {
      id: 'z-original',
      sessionId: 'main',
      sessionTitle: '主会话',
      role: 'user' as const,
      text: '当月工作清单',
      at: clock,
      status: 'done',
      ...(modern ? { sequence: 21 } : {}),
    }
    const first = {
      ...user,
      id: 'p-first',
      role: 'agent' as const,
      text: '先核对预算。',
      ...(modern ? { sequence: 22 } : {}),
    }
    const last = { ...first, id: 'a-later', text: '再核对凭证。', ...(modern ? { sequence: 23 } : {}) }
    ws('reply.delta', { id: last.id, sessionId: 'main', delta: '正在输入', seq: 1 })
    expect(await screen.findByText('正在输入')).toBeVisible()
    data.messages.main = [...data.messages.main, ...(modern ? [last, user, first] : [user, first, last])]
    ws('reply.done', { id: last.id, sessionId: 'main' })
    await screen.findByText('再核对凭证。')
    expect(
      [...document.querySelectorAll('.conversation-scroll [data-timeline-message]')].map((el) =>
        el.getAttribute('data-timeline-message')
      )
    ).toEqual(['main-1', user.id, first.id, last.id])
    ws('message.created', { ...last, status: 'streaming', text: '' })
    expect(screen.getByText('再核对凭证。')).toBeVisible()
    expect(screen.getAllByText('当月工作清单')).toHaveLength(1)
  }
)

it('跨会话借阅与重新进入使用相同的毫秒内顺序，创建实时帧先于 HTTP 也显示公开原文', async () => {
  const base = {
    sessionId: 'main',
    role: 'agent' as const,
    status: 'done',
    text: '上级第二条',
    id: 'parent-second',
    at,
    sequence: 31,
  }
  data.messages.main = [{ ...base, text: '主会话消息' }]
  data.messages.child = [{ ...base, sessionId: 'child', id: 'child-first', text: '本级第一条', sequence: 30 }]
  await openApp()
  openSession('child')
  await screen.findByText('本级第一条')
  fireEvent.click(await screen.findByRole('button', { name: /显示上级会话/ }))
  await screen.findByText('主会话消息')
  const ids = () =>
    Array.from(document.querySelectorAll('.conversation-scroll [data-timeline-message]'), (el) =>
      el.getAttribute('data-timeline-message')
    )
  expect(ids()).toEqual(['child-first', 'parent-second'])
  const live = { ...base, sessionId: 'child', id: 'live-last', text: '实时创建条目', sequence: 32 }
  ws('message.created', live)
  expect(screen.getByText('实时创建条目')).toBeVisible()
  expect(ids()).toEqual(['child-first', 'parent-second', 'live-last'])
  ws('message.created', { ...live, sessionId: 'main', id: 'private', text: '其他会话内容' })
  expect(screen.queryByText('其他会话内容')).toBeNull()
  data.messages.child.push(live)
  openSession('main')
  await screen.findByText('主会话消息')
  openSession('child')
  await screen.findByText('实时创建条目')
  fireEvent.click(await screen.findByRole('button', { name: /显示上级会话/ }))
  await screen.findByText('主会话消息')
  expect(ids()).toEqual(['child-first', 'parent-second', 'live-last'])
})
