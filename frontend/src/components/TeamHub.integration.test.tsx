import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { setupServer } from 'msw/node'
import { afterAll, afterEach, beforeAll, beforeEach, expect, it } from 'vitest'
import { TeamHub } from './TeamHub'

const server = setupServer()
const roster = { agents: [{ id: 'research', name: '研究助手', model: 'model-research' }, { id: 'engineer', name: '工程师', model: 'model-engineer' }, { id: 'auditor', name: '审校助手', model: 'model-auditor' }] }
let team: { id: string; name: string; leadSessionId: string; status: string } | null
let members: Array<{ id: string; sessionId: string; roleKey: string; agentId: string; name: string; status: string }>
let messages: Array<{ id: string; fromSessionId: string; toSessionId: string; payload: { content: string }; status: string; createdAt: number }>
let tasks: Array<{ id: string; sessionId: string; taskId: string; agentId: string; name: string; role: string; status: string; progress: number }>
let triggerCount: number
let triggerStatus: string
let failTriggerFire: boolean
let templateRoles: Array<{ roleKey: string; title: string; agentId: string }>
let actionBodies: Array<{ path: string; body: Record<string, unknown> }>
let boardSnapshots: Array<Array<{ taskId: string; sessionId: string; status: string; progress: number }>>
let boardPartial: boolean

beforeAll(() => server.listen())
afterAll(() => server.close())
beforeEach(() => {
  window.sessionStorage.clear()
  team = null
  members = []
  messages = []
  tasks = []
  triggerCount = 0
  triggerStatus = ''
  failTriggerFire = false
  templateRoles = []
  boardSnapshots = []
  actionBodies = []
  boardPartial = false
  server.use(
    http.get('/api/agents', () => HttpResponse.json(roster)),
    http.get('/api/sessions/:sessionId/team', () => HttpResponse.json({ team, members })),
    http.get('/api/team', ({ request }) => {
      const sessionId = new URL(request.url).searchParams.get('sessionId')
      const visibleTasks = tasks.filter(task => task.sessionId === sessionId)
      boardSnapshots.push(visibleTasks.map(({ taskId, sessionId: memberSessionId, status, progress }) => ({ taskId, sessionId: memberSessionId, status, progress })))
      return HttpResponse.json({
        members: team ? [
          ...members.map(member => ({ ...member, role: 'session', progress: 0 })),
          ...visibleTasks,
        ] : [],
        partial: boardPartial,
        warnings: boardPartial ? [{ code: 'child_projection_unavailable', message: '部分子会话成员暂不可读取，请刷新重试' }] : [],
      })
    }),
    http.get('/api/teams/:teamId/triggers', () => HttpResponse.json({ triggers: triggerCount ? [{ id: 'trigger-1', onEvent: 'deliverable_ready', status: triggerStatus || 'active', fromMemberId: members[0]?.id, toMemberId: members[1]?.id, retryCount: triggerStatus === 'fired' ? 1 : 0, maxRetries: 2 }] : [] })),
    http.get('/api/teams/:teamId/messages', ({ request }) => {
      const caller = new URL(request.url).searchParams.get('sessionId')
      if (!team || (caller !== team.leadSessionId && !members.some(member => member.sessionId === caller && member.status === 'active'))) return HttpResponse.json({ code: 'TEAM_ACCESS_DENIED' }, { status: 403 })
      return HttpResponse.json({ messages })
    }),
    http.post('/api/actions/team.template.upsert', async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      actionBodies.push({ path: '/api/actions/team.template.upsert', body })
      templateRoles = body.roles as typeof templateRoles
      return HttpResponse.json({ data: { id: 'template-1', version: 1 } })
    }),
    http.post('/api/actions/team.create', async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      actionBodies.push({ path: '/api/actions/team.create', body })
      team = { id: 'team-1', name: '研究评审组', leadSessionId: 'main', status: 'active' }
      const appliedRoles = body.templateId ? templateRoles : body.members as Array<{ roleKey: string; agentId: string; name: string }>
      members = appliedRoles.map((role, index) => ({ id: `m${index + 1}`, sessionId: index === 0 ? 'child-research' : 'child-review', roleKey: role.roleKey, agentId: role.agentId, name: 'title' in role ? role.title : role.name, status: 'active' }))
      return HttpResponse.json({ data: { team, members } })
    }),
    http.post('/api/actions/team.message.send', async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      actionBodies.push({ path: '/api/actions/team.message.send', body })
      messages = [{ id: 'msg-1', fromSessionId: 'child-research', toSessionId: 'child-review', payload: { content: String(body.content) }, status: 'delivered', createdAt: 1 }]
      return HttpResponse.json({ data: { id: 'msg-1', status: 'delivered' } })
    }),
    http.post('/api/actions/team.tasks.dispatch', async ({ request }) => {
      const body = await request.json() as { assignments: Array<{ memberId: string; title: string }>; goal: string }
      actionBodies.push({ path: '/api/actions/team.tasks.dispatch', body: body as unknown as Record<string, unknown> })
      tasks = body.assignments.map((assignment, index) => {
        const member = members.find(candidate => candidate.id === assignment.memberId)
        return { id: `task-${index + 1}`, taskId: `task-${index + 1}`, sessionId: member?.sessionId ?? '', agentId: member?.agentId ?? '', name: assignment.title, role: 'task', status: 'running', progress: 35 }
      })
      return HttpResponse.json({ data: { batchId: 'batch-1', tasks } })
    }),
    http.post('/api/actions/team.trigger.create', async ({ request }) => {
      actionBodies.push({ path: '/api/actions/team.trigger.create', body: await request.json() as Record<string, unknown> })
      triggerCount += 1
      triggerStatus = 'active'
      return HttpResponse.json({ data: { id: 'trigger-1' } })
    }),
    http.post('/api/actions/team.trigger.fire', async ({ request }) => {
      actionBodies.push({ path: '/api/actions/team.trigger.fire', body: await request.json() as Record<string, unknown> })
      if (failTriggerFire) return HttpResponse.json({ error: 'handoff unavailable' }, { status: 503 })
      triggerStatus = 'fired'
      return HttpResponse.json({ data: { id: 'trigger-1', status: 'fired', deliverableId: 'deliverable-1' } })
    }),
  )
})
afterEach(() => { cleanup(); server.resetHandlers() })

it('persists a role template and team through HTTP, reloads member messages, and applies reader isolation', async () => {
  const view = render(<TeamHub sessionId="main" />)
  expect(await screen.findByText('研究助手')).toBeVisible()
  fireEvent.change(screen.getByLabelText('团队名称'), { target: { value: '研究评审组' } })
  fireEvent.change(screen.getByLabelText('成员名称（逗号分隔）'), { target: { value: '研究员, 工程师' } })
  fireEvent.change(screen.getByLabelText('研究员 使用的智能体'), { target: { value: 'auditor' } })
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  await waitFor(() => expect(screen.getByLabelText('研究员 使用的智能体')).toHaveValue('auditor'))
  fireEvent.click(screen.getByRole('button', { name: '保存角色模板' }))
  expect(await screen.findByText(/角色模板已保存/)).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '使用已保存模板创建团队' }))
  expect((await screen.findAllByText('研究员')).length).toBeGreaterThan(0)
  expect(screen.getByText('child-research')).toBeVisible()
  expect(actionBodies.find(item => item.path.endsWith('team.create'))?.body).toMatchObject({ sessionId: 'main', templateId: 'template-1' })
  expect(actionBodies.find(item => item.path.endsWith('team.template.upsert'))?.body.roles).toMatchObject([
    { title: '研究员', agentId: 'auditor' }, { title: '工程师', agentId: 'engineer' },
  ])
  expect(members.map(member => member.agentId)).toEqual(['auditor', 'engineer'])

  fireEvent.change(screen.getByLabelText('发送团队内部消息'), { target: { value: '请开始评审' } })
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  expect(await screen.findByText('请开始评审')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '创建角色触发器' }))
  expect(await screen.findByText('deliverable_ready · active')).toBeVisible()
  failTriggerFire = true
  fireEvent.click(screen.getByRole('button', { name: '启动角色交接' }))
  expect(await screen.findByRole('alert')).toBeVisible()
  failTriggerFire = false
  fireEvent.click(screen.getByRole('button', { name: '启动角色交接' }))
  expect(await screen.findByText('deliverable_ready · fired')).toBeVisible()

  const outsider = await fetch('/api/teams/team-1/messages?sessionId=outsider')
  expect(outsider.status).toBe(403)
  const retired = await fetch('/api/teams/team-1/messages?sessionId=child-retired')
  expect(retired.status).toBe(403)
  const allowed = await fetch('/api/teams/team-1/messages?sessionId=child-research')
  expect((await allowed.json()).messages).toHaveLength(1)

  view.unmount()
  render(<TeamHub sessionId="main" />)
  expect(await screen.findByText('请开始评审')).toBeVisible()
  await waitFor(() => expect(screen.getByText('child-research')).toBeVisible())
  messages = [{ id: 'msg-empty', fromSessionId: 'child-research', toSessionId: 'child-review', payload: { content: '' }, status: 'delivered', createdAt: 2 }]
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  expect(await screen.findByText('团队内部消息')).toBeVisible()
})

it('dispatches separate member tasks over HTTP and refreshes their live task-board state', async () => {
  render(<TeamHub sessionId="main" />)
  fireEvent.change(await screen.findByLabelText('团队名称'), { target: { value: '研究评审组' } })
  fireEvent.click(screen.getByRole('button', { name: '创建团队与子会话' }))
  expect(await screen.findByText('研究评审组', { selector: 'strong' })).toBeVisible()
  fireEvent.change(screen.getByLabelText('团队任务目标'), { target: { value: '核验数据来源并给出结论' } })
  fireEvent.click(screen.getByRole('button', { name: '并行分派给团队成员' }))
  await waitFor(() => expect(actionBodies.some(item => item.path.endsWith('team.tasks.dispatch'))).toBe(true))
  expect(actionBodies.find(item => item.path.endsWith('team.tasks.dispatch'))?.body.assignments).toHaveLength(2)
  expect(await screen.findAllByText(/核验数据来源并给出结论/)).toHaveLength(2)
  await waitFor(() => {
    const running = boardSnapshots.flat().filter(task => task.status === 'running' && task.progress === 35)
    expect([...new Set(running.map(task => task.sessionId))].sort()).toEqual(['child-research', 'child-review'])
  })
  tasks = tasks.map(task => ({ ...task, status: 'done', progress: 100 }))
  await waitFor(() => expect(screen.getAllByText(/done · 100%/)).toHaveLength(2), { timeout: 5000 })
  const done = boardSnapshots.flat().filter(task => task.status === 'done' && task.progress === 100)
  expect([...new Set(done.map(task => task.sessionId))].sort()).toEqual(['child-research', 'child-review'])
  expect(tasks.map(task => task.sessionId)).toEqual(['child-research', 'child-review'])
})

it('shows a partial team board, keeps readable rows, and clears the warning after retry', async () => {
  team = { id: 'team-1', name: '研究评审组', leadSessionId: 'main', status: 'active' }
  members = [
    { id: 'm1', sessionId: 'child-research', roleKey: 'research', agentId: 'research', name: '研究员', status: 'active' },
    { id: 'm2', sessionId: 'child-review', roleKey: 'review', agentId: 'auditor', name: '审校员', status: 'active' },
  ]
  boardPartial = true
  render(<TeamHub sessionId="main" />)

  const warning = '部分子会话成员暂不可读取，请刷新重试'
  const loading = '正在加载团队与智能体…'
  expect(await screen.findByRole('alert')).toHaveTextContent(warning)
  expect(await screen.findByText('研究评审组', { selector: 'strong' })).toBeVisible()
  expect(screen.getByText('child-research')).toBeVisible()
  expect(screen.getByText('child-review')).toBeVisible()

  // Board warnings can clear while the retry is still fetching team messages.
  let release!: () => void
  const pending = new Promise<void>(resolve => { release = resolve })
  let caller: string | null = null
  server.use(http.get('/api/teams/team-1/messages', async ({ request }) => {
    caller = new URL(request.url).searchParams.get('sessionId')
    await pending
    return HttpResponse.json({ messages: [{
      id: 'retry-message', fromSessionId: 'child-research', toSessionId: 'child-review',
      payload: { content: '重试后更新的评审消息' }, status: 'delivered', createdAt: 1,
    }] })
  }))
  boardPartial = false
  try {
    fireEvent.click(screen.getByRole('button', { name: '重试' }))
    await waitFor(() => {
      expect(caller).toBe('main')
      expect(screen.queryByText(warning)).not.toBeInTheDocument()
      expect(screen.getByText(loading)).toBeVisible()
    })
  } finally {
    release()
  }
  expect(await screen.findByText('重试后更新的评审消息')).toBeVisible()
  expect(screen.queryByText(loading)).not.toBeInTheDocument()
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  expect(screen.getByText('研究评审组', { selector: 'strong' })).toBeVisible()
  expect(screen.getByText('child-research')).toBeVisible()
  expect(screen.getByText('child-review')).toBeVisible()
})

it('surfaces partial task-board polling and clears it when the full projection recovers', async () => {
  team = { id: 'team-1', name: '研究评审组', leadSessionId: 'main', status: 'active' }
  members = [
    { id: 'm1', sessionId: 'child-research', roleKey: 'research', agentId: 'research', name: '研究员', status: 'active' },
  ]
  tasks = [{ id: 'task-1', taskId: 'task-1', sessionId: 'child-research', agentId: 'research', name: '核验资料', role: 'task', status: 'running', progress: 35 }]
  render(<TeamHub sessionId="main" />)
  expect(await screen.findByText('核验资料')).toBeVisible()

  boardPartial = true
  expect(await screen.findByText('部分子会话成员暂不可读取，请刷新重试', {}, { timeout: 4000 })).toBeVisible()
  expect(screen.getByText('核验资料')).toBeVisible()

  boardPartial = false
  await waitFor(() => expect(screen.queryByText('部分子会话成员暂不可读取，请刷新重试')).not.toBeInTheDocument(), { timeout: 4000 })
  expect(screen.getByText('核验资料')).toBeVisible()
})

it('ignores a late team projection from the previous active session', async () => {
  let releaseOldResponse: (() => void) | undefined
  let oldResponseStarted = false
  const oldResponseObserved = new Promise<void>(resolve => {
    server.events.on('response:mocked', ({ request }) => {
      if (new URL(request.url).pathname === '/api/sessions/old-session/team') {
        resolve()
      }
    })
  })
  server.use(http.get('/api/sessions/:sessionId/team', async ({ params }) => {
    if (params.sessionId === 'old-session') {
      oldResponseStarted = true
      await new Promise<void>(resolve => { releaseOldResponse = resolve })
      return HttpResponse.json({ team: { id: 'old-team', name: '旧会话团队', leadSessionId: 'old-session', status: 'active' }, members: [] })
    }
    const nextTeam = { id: 'new-team', name: '新会话团队', leadSessionId: 'new-session', status: 'active' }
    team = nextTeam
    members = []
    return HttpResponse.json({ team: nextTeam, members: [] })
  }))
  const view = render(<TeamHub sessionId="old-session" />)
  await waitFor(() => expect(oldResponseStarted).toBe(true))
  view.rerender(<TeamHub sessionId="new-session" />)
  expect(await screen.findByText('新会话团队', { selector: 'strong' })).toBeVisible()
  await act(async () => {
    releaseOldResponse?.()
    await oldResponseObserved
  })
  expect(screen.getByText('新会话团队', { selector: 'strong' })).toBeVisible()
  expect(screen.queryByText('旧会话团队', { selector: 'strong' })).not.toBeInTheDocument()
})

it('keeps a completed mutation notice scoped to the session that submitted it', async () => {
  let releaseMutation: (() => void) | undefined
  let mutationStarted = false
  team = { id: 'old-team', name: '旧会话团队', leadSessionId: 'old-session', status: 'active' }
  members = [
    { id: 'old-1', sessionId: 'old-child-1', roleKey: 'r1', agentId: 'research', name: '研究员', status: 'active' },
    { id: 'old-2', sessionId: 'old-child-2', roleKey: 'r2', agentId: 'engineer', name: '工程师', status: 'active' },
  ]
  server.use(
    http.get('/api/sessions/:sessionId/team', ({ params }) => params.sessionId === 'new-session'
      ? HttpResponse.json({ team: null, members: [] })
      : HttpResponse.json({ team, members })),
    http.post('/api/actions/team.message.send', async ({ request }) => {
      actionBodies.push({ path: '/api/actions/team.message.send', body: await request.json() as Record<string, unknown> })
      mutationStarted = true
      await new Promise<void>(resolve => { releaseMutation = resolve })
      return HttpResponse.json({ data: { id: 'late-msg', status: 'delivered' } })
    }),
  )
  const view = render(<TeamHub sessionId="old-session" />)
  expect(await screen.findByText('旧会话团队', { selector: 'strong' })).toBeVisible()
  fireEvent.change(screen.getByLabelText('发送团队内部消息'), { target: { value: '旧会话中的待完成消息' } })
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  await waitFor(() => expect(mutationStarted).toBe(true))
  view.rerender(<TeamHub sessionId="new-session" />)
  expect(await screen.findByText('当前会话还没有团队。主会话可以保持为空。')).toBeVisible()
  expect(actionBodies.find(item => item.path.endsWith('team.message.send'))?.body.sessionId).toBe('old-session')
  await act(async () => {
    releaseMutation?.()
    await new Promise<void>(resolve => queueMicrotask(resolve))
  })
  expect(screen.queryByText('内部消息已投递')).not.toBeInTheDocument()
  expect(screen.queryByText('旧会话团队', { selector: 'strong' })).not.toBeInTheDocument()
  expect(screen.getByText('当前会话还没有团队。主会话可以保持为空。')).toBeVisible()
})
