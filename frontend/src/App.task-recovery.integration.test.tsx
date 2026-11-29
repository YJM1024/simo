import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, expect, it, vi } from 'vitest'
import App from './app'
import { at, MockWebSocket, projection, createSnapshot } from './App.test-utils'
import { installAppIntegration, frame, launch, openTab, right, row, scoped, task } from './App.integration.test-utils'
import type { TaskView } from './types'

const { server, useSnapshot } = installAppIntegration()
let snapshot: ReturnType<typeof createSnapshot>
let tasks: TaskView[]

beforeEach(() => {
  snapshot = createSnapshot()
  tasks = []
  useSnapshot(snapshot, () => tasks)
})

it('交付物分页失败后从任务组重新读取，重叠文件只显示一次，并能键盘切换到会话文件', async () => {
  const requests: Array<{ owner: string; before: string | null }> = []
  const file = (id: string, name: string, createdAt: number) => ({
    id, name, createdAt, mime: 'text/plain', size: 10, downloadUrl: `/api/fixtures/${id}`,
  })
  const first = file('f-new','已核对.txt',at + 3)
  const second = file('f-old','原始凭证.txt',at + 2)
  const third = file('f-other','附表.txt',at + 1)
  const fileScopes: string[] = []
  let refuseNext = true
  server.use(
    http.get(`${scoped}/deliverables`, ({ params, request }) => {
      const before = new URL(request.url).searchParams.get('before')
      requests.push({ owner: String(params.owner), before })
      if (before && refuseNext) {
        refuseNext = false
        return HttpResponse.json({ error: 'page unavailable' }, { status: 500 })
      }
      const group = { taskId: 'audit', taskTitle: '审计报告', taskStatus: 'done', files: before ? [first, second] : [first] }
      return HttpResponse.json({
        groups: before ? [group, { taskId: 'schedule', taskTitle: '复查进度', taskStatus: 'running', files: [third] }] : [group],
        total: 2, fileCount: 3, hasMore: !before,
      })
    }),
    http.get(`${scoped}/files`, ({ params }) => {
      fileScopes.push(String(params.owner))
      return HttpResponse.json({ files: [{ ...first, kind: 'artifact', source: {}, previewUrl: '/api/fixtures/f-new' }] })
    }),
  )
  const open = vi.spyOn(window, 'open').mockReturnValue(null)
  await launch()
  openTab('交付物')
  expect(await right().findByText('已核对.txt')).toBeVisible()
  fireEvent.click(await right().findByRole('button', { name: '加载更多' }))
  expect(await right().findByRole('alert')).toHaveTextContent('交付物加载失败')
  fireEvent.click(right().getByRole('button', { name: '重试' }))
  await right().findByText('已核对.txt')
  fireEvent.click(await right().findByRole('button', { name: '加载更多' }))
  expect(await right().findByText('原始凭证.txt')).toBeVisible()
  expect(right().getAllByText('已核对.txt')).toHaveLength(1)
  expect(right().getByText('附表.txt')).toBeVisible()
  expect(requests.filter(request => request.before)).toEqual([
    { owner: 'main', before: String(at + 3) }, { owner: 'main', before: String(at + 3) },
  ])
  fireEvent.click(right().getByRole('button', { name: '下载 原始凭证.txt' }))
  expect(open).toHaveBeenCalledWith('/api/fixtures/f-old', '_blank', 'noopener')
  fireEvent.keyDown(right().getByRole('tab', { name: '任务交付物' }), { key: 'End' })
  expect(right().getByRole('tab', { name: '文件' })).toHaveFocus()
  const files = right().getByRole('tabpanel', { name: '文件' })
  expect(await within(files).findByText('已核对.txt')).toBeVisible()
  expect(fileScopes).toEqual(['main'])
})

it('服务端拒绝恢复时保留原暂停点，重试回执更新消息卡和详情且不重跑已完成步骤', async () => {
  let current = task({ status: 'pending', displayStatus: 'pending', waitingReason: 'resource', progress: 50 })
  tasks = [current]
  snapshot.messages.main.push({
    id: 'paused-card', sessionId: 'main', role: 'agent', category: 'task', taskId: current.id,
    text: '审计任务等待额度', status: 'done', at: at + 1,
  })
  const resumeCalls: unknown[] = []
  const finished = { id: 'finished', seq: 1, title: '下载原始数据', status: 'done', traceCount: 0 }
  const paused = { id: 'paused', seq: 2, title: '校验总账', status: 'pending', traceCount: 0 }
  const reads: string[] = []
  server.use(
    http.get(`${scoped}/tasks/audit`, ({ params, request }) => {
      expect(request.headers.get('accept')).toContain('application/vnd.simo.task-detail+json')
      reads.push(String(params.owner))
      return HttpResponse.json({
        task: current, currentStepId: paused.id,
        steps: [finished, { ...paused, status: current.status === 'running' ? 'running' : 'pending' }],
        traces: [], deliverables: [],
      })
    }),
    http.post(`${scoped}/tasks/audit/resume`, async ({ params, request }) => {
      resumeCalls.push({ owner: params.owner, body: await request.json() })
      if (resumeCalls.length === 1) return HttpResponse.json({ code: 'task_state_conflict', currentStatus: 'blocked' }, { status: 409 })
      current = { ...current, status: 'running', displayStatus: 'running', waitingReason: undefined, updatedAt: at + 1 }
      tasks = [current]
      return HttpResponse.json({ resumedStepId: paused.id, task: current })
    }),
  )
  await launch()
  fireEvent.click(await screen.findByRole('button', { name: '查看任务：审计报告' }))
  const details = within(await screen.findByLabelText('任务详情'))
  await details.findByText('校验总账')
  expect(details.getByText(/恢复后从第 2 步「校验总账」继续/)).toBeVisible()
  fireEvent.click(details.getByRole('button', { name: '恢复任务' }))
  expect(await details.findByRole('alert')).toHaveTextContent('任务状态已变化（当前未开始），请刷新后重试')
  expect(details.getByText(/已完成步骤不会重跑/)).toBeVisible()
  fireEvent.click(details.getByRole('button', { name: '恢复任务' }))
  expect(await details.findByText('已从第 2 步「校验总账」继续')).toBeVisible()
  expect(details.queryByRole('alert')).toBeNull()
  expect(resumeCalls).toEqual(Array(2).fill({ owner: 'main', body: {reason: '用户从任务卡恢复'} }))
  await waitFor(() => expect(reads.length).toBeGreaterThanOrEqual(2))
  expect(new Set(reads)).toEqual(new Set(['main']))
})

it('概览读取直属子会话与交付物，折叠按会话保存，失败的正文读取仍可重试', async () => {
  snapshot.tree[0].children?.push({ id: 'finance', title: '账本子会话', parentId: 'main', createdAt: at + 3, archived: 0, pinned: false })
  snapshot.messages.finance = [{ id: 'finance-note', sessionId: 'finance', role: 'user', text: '子会话核对结果', status: 'done', at: at + 3 }]
  let contentRequests = 0
  const doc = vi.spyOn(window, 'open').mockReturnValue(null)
  server.use(
    http.get(`${scoped}/spec-projection`, ({ params }) => {
      const id = String(params.owner)
      return HttpResponse.json({ ...projection(id), goal: id === 'main' ? '审计现状' : '核对账本细节',
        inputs: ['账本'], constraints: ['本月'],
        childSessionCount: id === 'main' ? 2 : 0,
        childSessionIds: id === 'main' ? ['child', 'finance'] : [],
        deliverables: id === 'main' ? {total: 1, hasMore: false, items: [{id: 'old-doc', name: '旧版凭据', createdAt: at}]} : projection(id).deliverables,
      })
    }),
    http.get('/api/artifacts/old-doc/content', () => {
      contentRequests += 1
      return contentRequests === 1 ? new HttpResponse(null, {status: 503}) : HttpResponse.text('凭证 <82> & 待复核')
    }),
  )
  await launch()
  expect(await right().findByText('审计现状')).toBeVisible()
  expect(right().getByText('本月 · 账本')).toBeVisible()
  const goal = right().getByRole('button', {name: '目标'})
  fireEvent.click(goal)
  expect(goal).toHaveAttribute('aria-expanded', 'false')
  expect(right().queryByText('审计现状')).toBeNull()
  const asset = () => right().getByRole('button', {name: /旧版凭据/})
  fireEvent.click(asset())
  expect(await right().findByText('交付物读取失败（503）')).toBeVisible()
  expect(doc).not.toHaveBeenCalled()
  fireEvent.click(right().getByRole('button', {name: '重试'}))
  await right().findByRole('button', {name: /旧版凭据/})
  const write = vi.fn()
  const close = vi.fn()
  doc.mockReturnValue({document: {write, close}} as unknown as Window)
  fireEvent.click(asset())
  await waitFor(() => expect(write).toHaveBeenCalledWith(expect.stringContaining('凭证 &lt;82&gt; &amp; 待复核')))
  expect(close).toHaveBeenCalledTimes(1)
  fireEvent.click(right().getByRole('button', {name: '含 2 个子会话'}))
  fireEvent.click(await right().findByRole('button', {name: /账本子会话/}))
  expect(await screen.findByText('子会话核对结果')).toBeVisible()
  expect(await right().findByText('核对账本细节')).toBeVisible()
  fireEvent.click(row('main'))
  await screen.findByText('主会话消息')
  expect(await right().findByRole('button', {name: '目标'})).toHaveAttribute('aria-expanded', 'false')
  expect(right().queryByText('审计现状')).toBeNull()
})

it('漏帧时后台单次补取未出现在列表的详情任务，失败保留上一次进度，成功只补任务快照', async () => {
  const initial = task({id: 'unlisted', title: '预算以外的任务', mode: 'explore'})
  tasks = [task({id: 'other', title: '另外一个任务'})]
  snapshot.messages.main.push({
    id: 'unlisted-msg', sessionId: 'main', role: 'agent', category: 'task', taskId: initial.id,
    text: initial.title, status: 'done', at: at + 1,
  })
  const reads: Array<{owner: string; traceLimit: string | null}> = []
  const collection: string[] = []
  let transientFailure = true
  const trace = {id: 't', taskId: 'unlisted', seq: 1, category: 'action', at: at + 2, text: '首次载入保留的轨迹'};
  server.use(
    http.get(`${scoped}/tasks`, ({ params }) => {
      collection.push(String(params.owner))
      const visible = params.owner === 'main' ? tasks : []
      return HttpResponse.json({tasks: visible, counts: {all: visible.length, pending: 0, running: visible.length, done: 0, failed: 0}, total: visible.length, hasMore: false})
    }),
    http.get(`${scoped}/tasks/unlisted`, ({params, request}) => {
      const traceLimit = new URL(request.url).searchParams.get('traceLimit')
      reads.push({owner: String(params.owner), traceLimit})
      if (traceLimit === '1' && transientFailure) return HttpResponse.json({error: 'temporary'}, {status: 503})
      return HttpResponse.json({
        task: traceLimit === '1' ? {...initial, progress: 70, updatedAt: at + 10} : initial,
        steps: [], traces: traceLimit === '1' ? [] : [trace], deliverables: [],
      })
    }),
  )
  vi.useFakeTimers({toFake: ['setInterval', 'clearInterval']})
  try {
    await launch()
    fireEvent.click(await screen.findByRole('button', {name: '查看任务：预算以外的任务'}))
    const detail = within(await screen.findByLabelText('任务详情'))
    expect(await detail.findByText(/进度 20%/)).toBeVisible()
    expect(detail.getByText('首次载入保留的轨迹')).toBeVisible()
    await act(async () => { await vi.advanceTimersByTimeAsync(4000) })
    await waitFor(() => expect(reads).toContainEqual({owner: 'main', traceLimit: '1'}))
    expect(detail.getByText(/进度 20%/)).toBeVisible()
    expect(detail.queryByRole('alert')).toBeNull()
    transientFailure = false
    await act(async () => { await vi.advanceTimersByTimeAsync(4000) })
    expect(await detail.findByText(/进度 70%/)).toBeVisible()
    expect(detail.getByText('首次载入保留的轨迹')).toBeVisible()
    fireEvent.keyDown(window, {key: 'Escape'})
    await waitFor(() => expect(screen.queryByLabelText('任务详情')).toBeNull())
    fireEvent.click(row('child'))
    await screen.findByText('子会话消息')
    const previous = collection.filter(owner => owner === 'main').length
    await act(async () => { await vi.advanceTimersByTimeAsync(4200) })
    expect(collection.filter(owner => owner === 'main')).toHaveLength(previous)
    expect(collection).toContain('child')
  } finally {
    vi.useRealTimers()
  }
})

it('窄屏右栏跟随输入区尺寸，Escape 和遮罩各自关闭，切换会话仍保留会话内容', async () => {
  const resize = vi.fn()
  vi.stubGlobal('ResizeObserver', class {
    observe(node: Element) { resize(node) }
    disconnect() {}
  })
  const saved = Object.getOwnPropertyDescriptor(window, 'matchMedia')
  Object.defineProperty(window, 'matchMedia', {configurable: true, value: vi.fn((query: string) => ({matches: query.includes('760px'), media: query, addEventListener() {}, removeEventListener() {}}))})
  try {
    await launch()
    const composer = document.querySelector<HTMLElement>('.composer')!
    vi.spyOn(composer, 'getBoundingClientRect').mockReturnValue(new DOMRect(100, 640, 500, 120))
    openTab('交付物')
    await right().findByText('本会话还没有交付物')
    const aside = screen.getByLabelText('会话右栏')
    expect(aside).toHaveAttribute('data-drawer-open', 'true')
    expect(aside.style.getPropertyValue('--insp-drawer-bottom')).toBe(`${window.innerHeight - 640 + 8}px`)
    expect(resize).toHaveBeenCalledWith(composer)
    fireEvent.keyDown(window, {key: 'Escape'})
    expect(aside).not.toHaveAttribute('data-drawer-open')
    openTab('概览')
    expect(aside).toHaveAttribute('data-drawer-open', 'true')
    fireEvent.click(right().getAllByRole('button', {name: '关闭右栏'})[0])
    expect(aside).not.toHaveAttribute('data-drawer-open')
    fireEvent.click(row('child'))
    expect(await screen.findByText('子会话消息')).toBeVisible()
    expect(aside).toHaveAttribute('data-session', 'child')
  } finally {
    if (saved) Object.defineProperty(window, 'matchMedia', saved)
    else Reflect.deleteProperty(window, 'matchMedia')
    vi.unstubAllGlobals()
    vi.stubGlobal('WebSocket', MockWebSocket)
  }
})

it('任务卡确认在真实授权端点可重试，取消另一张卡只影响自己的任务', async () => {
  tasks = [
    task({ id: 'await-confirm', title: '批准对账', status: 'blocked', displayStatus: 'pending', waitingReason: 'confirmation' }),
    task({ id: 'await-cancel', title: '取消导出', status: 'blocked', displayStatus: 'pending', waitingReason: 'confirmation' }),
  ]
  snapshot.messages.main.push(...tasks.map((item, i) => ({
    id: item.id + '-msg', sessionId: 'main', role: 'agent' as const, category: 'task' as const,
    taskId: item.id, text: item.title, status: 'done' as const, at: at + 12 + i,
  })))
  const mutations: Array<{owner: string; taskId: string; decision: string}> = []
  let refuseApproval = true
  server.use(http.post(`${scoped}/tasks/:taskId/confirmation`, async ({ params, request }) => {
    const { decision } = await request.json() as {decision: string}
    mutations.push({owner: String(params.owner), taskId: String(params.taskId), decision})
    if (refuseApproval) return HttpResponse.json({code: 'permission_denied'}, {status: 403})
    tasks = tasks.map(item => item.id === params.taskId ? { ...item, waitingReason: undefined,
      status: decision === 'confirm' ? 'running' : 'cancelled',
      displayStatus: decision === 'confirm' ? 'running' : 'failed', updatedAt: at + 20 } : item)
    return new HttpResponse(null, {status: 204})
  }))
  await launch()
  const approve = within((await screen.findByRole('button', {name: '查看任务：批准对账'})).closest('article')!)
  const cancel = within(screen.getByRole('button', {name: '查看任务：取消导出'}).closest('article')!)
  fireEvent.click(await approve.findByRole('button', {name: '确认'}))
  expect(await approve.findByRole('alert')).toHaveTextContent('没有权限执行该任务操作')
  expect(cancel.queryByRole('alert')).toBeNull()
  refuseApproval = false
  fireEvent.click(approve.getByRole('button', {name: '确认'}))
  expect(await approve.findByText('进行中')).toBeVisible()
  expect(approve.queryByRole('alert')).toBeNull()
  fireEvent.click(cancel.getByRole('button', {name: '取消'}))
  expect(await cancel.findByText('失败')).toBeVisible()
  expect(approve.getByText('进行中')).toBeVisible()
  expect(mutations).toEqual([
    {owner: 'main', taskId: 'await-confirm', decision: 'confirm'},
    {owner: 'main', taskId: 'await-confirm', decision: 'confirm'},
    {owner: 'main', taskId: 'await-cancel', decision: 'cancel'},
  ])
})

it('待确认方案随时钟显示临界提醒，拒绝只更新该方案与规格总览', async () => {
  const now = Date.now()
  const creation = now - 12 * 60 * 60 * 1000 + 15_000
  const plan = { id: 'pending-plan', sessionId: 'main', attempt: 1, taskIds: [], childSessionIds: [], complexity: 'C2', status: 'pending' as const, requestText: '完成抽查',
    planSteps: ['汇总抽样票据'], taskCount: 1, childSessionCount: 1, createdAt: creation }
  const message = { id: 'decision', sessionId: 'main', role: 'agent' as const, category: 'confirmation' as const,
    status: 'done' as const, at: creation, text: '等待方案结果', taskPlan: plan }
  snapshot.messages.main.push(message)
  const rejections: unknown[] = []
  const taskWrites = vi.fn()
  server.use(
    http.get(`${scoped}/spec-projection`, ({params}) => HttpResponse.json({ ...projection(String(params.owner)),
      oldestPendingPlanAt: rejections.length ? undefined : creation, pendingConfirmations: {total: rejections.length ? 0 : 1},
    })),
    http.post(`${scoped}/task-plans/pending-plan/reject`, async ({params, request}) => {
      const payload = await request.json() as {reason: string}
      rejections.push({owner: params.owner, payload})
      const rejected = {...plan, status: 'rejected' as const, rejectedReason: payload.reason}
      snapshot.messages.main = snapshot.messages.main.map(item => item.id === message.id ? {...item, taskPlan: rejected} : item)
      return HttpResponse.json({plan: rejected})
    }),
    http.post(`${scoped}/tasks`, () => { taskWrites(); return HttpResponse.json({ok: true}) }),
  )
  vi.useFakeTimers({toFake: ['Date', 'setTimeout', 'clearTimeout', 'setInterval', 'clearInterval']})
  vi.setSystemTime(now)
  try {
    render(<App />)
    await vi.waitFor(() => expect(screen.getByText(/已等待 .* 分钟未确认/)).toBeVisible())
    expect(right().getByText('待确认 1')).toBeVisible()
    await act(async () => { await vi.advanceTimersByTimeAsync(30_001) })
    expect(right().getByText('待确认超时')).toBeVisible()
    expect(screen.getByText('待确认超时（超过 12 小时），方案不会自动执行。')).toBeVisible()
    expect(taskWrites).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', {name: '拒绝'}))
    await vi.waitFor(() => expect(screen.getByText('已拒绝，未创建任何任务或子会话（用户拒绝方案）。')).toBeVisible())
    expect(rejections).toEqual([{owner: 'main', payload: {reason: '用户拒绝方案'}}])
    await act(async () => { await vi.advanceTimersByTimeAsync(320) })
    await vi.waitFor(() => expect(right().queryByText('待确认 1')).toBeNull())
    expect(right().getByText('本会话还没有任务。')).toBeVisible()
    expect(taskWrites).not.toHaveBeenCalled()
  } finally {
    vi.useRealTimers()
  }
})

it('任务图读取失败后重试空快照，随后成功显示依赖和详情中的轨迹及文件', async () => {
  const completed = task({id: 'audit-done', title: '验收记录', status: 'done', displayStatus: 'done', progress: 100})
  tasks = [completed, task()]
  const graphCalls: string[] = []
  const longText = '检查银行回单对应的账本序号，'.repeat(14)
  const open = vi.spyOn(window, 'open').mockReturnValue(null)
  server.use(
    http.get(`${scoped}/tasks/graph`, ({params}) => {
      graphCalls.push(String(params.owner))
      if (graphCalls.length === 1) return HttpResponse.json({code: 'mutation_in_progress'}, {status: 409})
      if (graphCalls.length === 2) return HttpResponse.json({ nodes: [], edges: [], layers: [], total: 0 })
      return HttpResponse.json({nodes: tasks, edges: [{from: completed.id, to: 'audit'}], layers: [], total: 2})
    }),
    http.get(`${scoped}/tasks/audit-done`, () => HttpResponse.json({
      task: completed, steps: [{id: 'reconcile', seq: 1, title: '整理完成', status:'done', traceCount:1}],
      traces: [{id:'long-action', taskId:completed.id, stepId:'reconcile', seq:1, category:'action', tool:'read_file', text:longText, at:at + 1}],
      deliverables: [{id:'result-file', name:'核对结果.pdf', mime:'application/pdf', size:750_900, createdAt:at + 1, previewUrl:'/api/fixture/preview'}],
    })),
  )
  await launch()
  const graphButton = await screen.findByRole('button', {name: '任务图'})
  await waitFor(() => expect(graphButton).toBeEnabled())
  fireEvent.click(graphButton)
  const graph = within(await screen.findByRole('dialog', {name: '任务图'}))
  expect(await graph.findByRole('alert')).toHaveTextContent('任务图加载失败')
  fireEvent.click(graph.getByRole('button', {name:'重试'}))
  expect(await graph.findByText('本会话还没有任务')).toBeVisible()
  fireEvent.keyDown(window, {key:'Escape'})
  expect(screen.queryByRole('dialog', {name:'任务图'})).toBeNull()
  fireEvent.click(graphButton)
  const fetchedGraph = within(await screen.findByRole('dialog', {name:'任务图'}))
  const node = await fetchedGraph.findByRole('button', {name: /验收记录/})
  expect(node).toBeVisible()
  expect(document.querySelector('.task-graph-edge[data-from="audit-done"][data-to="audit"]')).toHaveAttribute('data-style', 'solid')
  expect(graphCalls).toEqual(['main','main','main'])
  fireEvent.click(node)
  const detail = within(await screen.findByRole('dialog', {name:'任务详情'}))
  expect(screen.queryByRole('dialog', {name:'任务图'})).toBeNull()
  expect(await detail.findByText('read_file')).toBeVisible()
  fireEvent.click(detail.getByRole('button', {name:'展开'}))
  expect(detail.getByText(longText)).toHaveClass('is-expanded')
  fireEvent.click(detail.getByRole('button', {name:'收起'}))
  expect(detail.getByText(longText)).not.toHaveClass('is-expanded')
  fireEvent.click(detail.getByRole('button', {name:'打开 核对结果.pdf'}))
  expect(open).toHaveBeenCalledWith('/api/fixture/preview', '_blank', 'noopener')
})

it('任务列表补齐等待步骤刻度，任务消息中的进度链接打开同任务，跨会话缺失详情只展示通用错误', async () => {
  const traced = task({id:'progress-audit', title:'交叉校验', progress:45,
    steps: ['done', 'skipped', 'failed', 'running', 'pending'].map((status, index) => ({status, id: `tick-${index}`, title: `步骤${index + 1}`})),
  })
  tasks = [traced]
  snapshot.messages.main.push({id:'progress-msg', sessionId:'main', role:'agent', category:'progress', status:'done',
    text:'对账工作超过半程', taskId:traced.id, at:at + 8,
  })
  const detailedReads: Array<{owner:unknown; accept:string|null}> = []
  let returnOtherOwner = true
  server.use(http.get(`${scoped}/tasks/progress-audit`, ({params, request}) => {
    detailedReads.push({owner:params.owner, accept: request.headers.get('accept')})
    if (returnOtherOwner) return HttpResponse.json({task:{...traced, sessionId:'child', title:'不可显示的另一个会话账本'}, steps:[], traces:[], deliverables:[]})
    return HttpResponse.json({task:traced, steps:[], traces:[], deliverables:[]})
  }))
  await launch()
  const messageLink = await screen.findByRole('button', {name: '任务：交叉校验'})
  fireEvent.click(messageLink)
  const detail = within(await screen.findByRole('dialog', {name:'任务详情'}))
  expect(await detail.findByText('任务不存在')).toBeVisible()
  expect(detail.queryByText('不可显示的另一个会话账本')).toBeNull()
  returnOtherOwner = false
  fireEvent.click(detail.getByRole('button', {name: '重试'}))
  expect(await detail.findByRole('heading', {name:traced.title})).toBeVisible()
  fireEvent.keyDown(window, {key:'Escape'})
  openTab(/任务/)
  const item = await right().findByText(traced.title)
  const card = item.closest('.task-card')!
  expect(card).toHaveTextContent('45%')
  expect(Array.from(card.querySelectorAll('.task-tick')).map(tick => tick.getAttribute('data-state'))).toEqual(['done','done','failed','running','idle'])
  expect(detailedReads).toEqual(Array(2).fill({owner:'main', accept:'application/vnd.simo.task-detail+json, application/json;q=0.5'}))
})

it('已排定的旧任务不会在迟到进度下回退，新尝试可以再次从较低进度运行', async () => {
  const current = task({id:'retryable', title:'可重试的汇总', progress:65, attempt:2, updatedAt:at + 200})
  tasks = [current]
  await launch()
  openTab(/任务/)
  const name = await right().findByText('可重试的汇总')
  const card = name.closest<HTMLElement>('.task-card')!
  expect(card).toHaveTextContent('65%')
  const event = (values: object, sequence: number) => frame('task.progress', {taskId:current.id, sessionId:'main', ...values}, sequence)
  event({attempt:1, progress:80, updatedAtMs:at + 201}, 601)
  event({attempt:2, progress:80, updatedAtMs:at + 100}, 602)
  event({attempt:2, progress:45}, 603)
  await waitFor(() => expect(card).toHaveTextContent('65%'))
  event({attempt:2, progress:93, updatedAtMs:at + 210}, 604)
  await waitFor(() => expect(card).toHaveTextContent('93%'))
  event({attempt:3, progress:5}, 605)
  await waitFor(() => expect(card).toHaveTextContent('5%'))
  expect(card).toHaveTextContent('尝试 3')
  event({attempt:2, progress:100}, 606)
  event({attempt:3, progress:7}, 607)
  await waitFor(() => expect(card).toHaveTextContent('7%'))
  expect(card).toHaveTextContent('尝试 3')
})

it('旧会话详情恢复尚未返回时，切到新会话保留新上下文，新锁不会被旧失败覆盖', async () => {
  const waiting = (owner:string) => task({id:owner + '-pending', sessionId:owner, title:owner === 'main' ? '原会话对账' : '新会话审计',
    status:'blocked', displayStatus:'pending', waitingReason:'resource'})
  tasks = [waiting('main'), waiting('child')]
  for (const pending of tasks) snapshot.messages[pending.sessionId].push({
    id:pending.id + '-card', sessionId:pending.sessionId, role:'agent', category:'task', text:pending.title,
    taskId:pending.id, status:'done', at:at + 35,
  })
  let release!: () => void
  const firstResume = new Promise<void>(resolve => {release=resolve})
  const resumeScopes: string[] = []
  server.use(
    http.post(`${scoped}/tasks/:taskId/resume`, async ({params}) => {
      resumeScopes.push(String(params.owner))
      if (params.owner === 'main') {
        await firstResume
        return HttpResponse.json({code:'permission_denied'}, {status:403})
      }
      return HttpResponse.json({task:{steps:[{id:'start-here', title:'继续明细核查', status:'running'}]}})
    }),
  )
  const card = (title:string) => within(screen.getByRole('button',{name:`查看任务：${title}`}).closest('article')!)
  try {
    await launch()
    const original = card('原会话对账')
    fireEvent.click(await original.findByRole('button',{name:'恢复'}))
    await waitFor(() => expect(resumeScopes).toEqual(['main']))
    fireEvent.click(row('child'))
    await screen.findByText('子会话消息')
    const next = card('新会话审计')
    fireEvent.click(await next.findByRole('button',{name:'恢复'}))
    await waitFor(() => expect(resumeScopes).toEqual(['main','child']))
    release()
    await waitFor(() => expect(next.getByRole('button',{name:'恢复'})).toBeEnabled())
    expect(next.queryByRole('alert')).toBeNull()
    expect(screen.queryByText('没有权限执行该任务操作')).toBeNull()
    expect(row('child')).toHaveAttribute('aria-current','page')
  } finally {
    release()
  }
})

it('侧栏恢复宽屏折叠记忆，交付物还有更多通过真实列表载入，切换不丢各会话选择', async () => {
  const projectionFile = {id:'openable',name:'最近核对.md',createdAt:at,previewUrl:'/api/applied/preview'}
  const downloadFile = {id:'downloadable',name:'原始表格.csv',createdAt:at,downloadUrl:'/api/applied/download'}
  server.use(
    http.get(`${scoped}/spec-projection`, ({params}) => HttpResponse.json({
      ...projection(String(params.owner)), deliverables:{items:[projectionFile,downloadFile],total:3,hasMore:true},
    })),
    http.get(`${scoped}/deliverables`, () => HttpResponse.json({
      groups:[{taskId:'saved-result',taskTitle:'已核对工作',taskStatus:'done',files:[
        {id:'older-result',name:'上期记录.md',mime:'text/markdown',size:5,createdAt:at},
      ]}],fileCount:3,total:1,hasMore:false,
    })),
  )
  const open = vi.spyOn(window, 'open').mockReturnValue(null)
  const app = await launch()
  const aside = screen.getByLabelText('会话右栏')
  fireEvent.click(await right().findByRole('button',{name:/最近核对/}))
  expect(open).toHaveBeenCalledWith('/api/applied/preview','_blank','noopener,noreferrer')
  fireEvent.click(await right().findByRole('button',{name:/原始表格/}))
  expect(open).toHaveBeenCalledWith('/api/applied/download','_blank','noopener,noreferrer')
  openTab('概览')
  expect(aside).toHaveAttribute('data-collapsed','true')
  expect(localStorage.getItem('simo.insp.collapsed.main')).toBe('1')
  expect(right().queryByRole('button',{name:/最近核对/})).toBeNull()
  fireEvent.click(row('child'))
  await screen.findByText('子会话消息')
  expect(aside).toHaveAttribute('data-collapsed','false')
  fireEvent.click(row('main'))
  await screen.findByText('主会话消息')
  expect(aside).toHaveAttribute('data-collapsed','true')
  openTab('概览')
  fireEvent.click(await right().findByRole('button',{name:'还有 1 个'}))
  expect(await right().findByText('上期记录.md')).toBeVisible()
  expect(aside).toHaveAttribute('data-tab','deliverables')
  app.unmount()
  expect(localStorage.getItem('simo.insp.collapsed.main')).toBe('0')
})

it('从消息任务卡打开详情后焦点留在对话框内，最后可用 Escape 回到原任务入口', async () => {
  const visible = task({id:'accessible', title:'辅助输入核对'})
  tasks = [visible]
  snapshot.messages.main.push({id:'task-accessible',sessionId:'main',role:'agent',category:'task',taskId:visible.id,text:visible.title,status:'done',at:at + 1})
  const file = {id:'accessible-file', name:'账本审阅.txt',mime:'text/plain',size:52,createdAt:at,downloadUrl:'/api/file.txt'}
  server.use(http.get(`${scoped}/tasks/accessible`, () => HttpResponse.json({
    task: visible, steps: [], traces: [], deliverables: [file],
  })))
  await launch()
  const source = await screen.findByRole('button',{name:'查看任务：辅助输入核对'})
  act(() => source.focus())
  fireEvent.click(source)
  const dialog = await screen.findByRole('dialog',{name:'任务详情'})
  const close = within(dialog).getByRole('button',{name:'关闭任务详情'})
  const download = await within(dialog).findByRole('button',{name:'打开 账本审阅.txt'})
  expect(document.body.style.overflow).toBe('hidden')
  expect(document.querySelector('.sidebar')).toHaveAttribute('inert')
  const layout = vi.spyOn(HTMLElement.prototype, 'offsetParent', 'get').mockImplementation(function (this: HTMLElement) {
    return dialog.contains(this) ? dialog : null
  })
  try {
    act(() => close.focus())
    fireEvent.keyDown(close,{key:'Tab',shiftKey:true})
    expect(download).toHaveFocus()
    fireEvent.keyDown(download,{key:'Tab'})
    expect(close).toHaveFocus()
    fireEvent.keyDown(window,{key:'Escape'})
    expect(screen.queryByRole('dialog',{name:'任务详情'})).toBeNull()
    expect(document.querySelector('.sidebar')).not.toHaveAttribute('inert')
    expect(document.body.style.overflow).toBe('')
    expect(source).toHaveFocus()
  } finally {
    layout.mockRestore()
  }
})
