import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { setupServer } from 'msw/node'
import { afterAll, afterEach, beforeAll, beforeEach, expect, it } from 'vitest'
import { TeamHub } from './TeamHub'

const server = setupServer()
const roster = { agents: [{ id: 'research', name: '研究助手', model: 'model-research' }, { id: 'review', name: '评审助手', model: 'model-review' }] }
let team: { id: string; name: string; leadSessionId: string; status: string } | null
let members: Array<{ id: string; sessionId: string; roleKey: string; agentId: string; name: string; status: string }>
let messages: Array<{ id: string; fromSessionId: string; toSessionId: string; payload: { content: string }; status: string; createdAt: number }>
let tasks: Array<{ id: string; sessionId: string; taskId: string; agentId: string; name: string; role: string; status: string; progress: number }>
let triggerCount: number
let actionBodies: Array<{ path: string; body: Record<string, unknown> }>
let boardReads: number

beforeAll(() => server.listen())
afterAll(() => server.close())
beforeEach(() => {
  window.sessionStorage.clear()
  team = null
  members = []
  messages = []
  tasks = []
  triggerCount = 0
  boardReads = 0
  actionBodies = []
  server.use(
    http.get('/api/agents', () => HttpResponse.json(roster)),
    http.get('/api/sessions/:sessionId/team', () => HttpResponse.json({ team, members })),
    http.get('/api/team', ({ request }) => {
      const sessionId = new URL(request.url).searchParams.get('sessionId')
      boardReads += 1
      if (boardReads > 8) tasks = tasks.map(task => ({ ...task, status: 'done', progress: 100 }))
      return HttpResponse.json({ members: team ? [
        ...members.map(member => ({ ...member, role: 'session', progress: 0 })),
        ...tasks.filter(task => task.sessionId === sessionId),
      ] : [] })
    }),
    http.get('/api/teams/:teamId/triggers', () => HttpResponse.json({ triggers: triggerCount ? [{ id: 'trigger-1', onEvent: 'deliverable_ready', status: 'active', fromMemberId: members[0]?.id, toMemberId: members[1]?.id, retryCount: 0, maxRetries: 2 }] : [] })),
    http.get('/api/teams/:teamId/messages', ({ request }) => {
      const caller = new URL(request.url).searchParams.get('sessionId')
      if (!team || (caller !== team.leadSessionId && !members.some(member => member.sessionId === caller && member.status === 'active'))) return HttpResponse.json({ code: 'TEAM_ACCESS_DENIED' }, { status: 403 })
      return HttpResponse.json({ messages })
    }),
    http.post('/api/actions/team.template.upsert', async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      actionBodies.push({ path: '/api/actions/team.template.upsert', body })
      return HttpResponse.json({ data: { id: 'template-1', version: 1 } })
    }),
    http.post('/api/actions/team.create', async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      actionBodies.push({ path: '/api/actions/team.create', body })
      team = { id: 'team-1', name: '研究评审组', leadSessionId: 'main', status: 'active' }
      members = [
        { id: 'm1', sessionId: 'child-research', roleKey: 'member-1', agentId: 'research', name: '研究员', status: 'active' },
        { id: 'm2', sessionId: 'child-review', roleKey: 'member-2', agentId: 'review', name: '评审员', status: 'active' },
      ]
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
      boardReads = 0
      return HttpResponse.json({ data: { batchId: 'batch-1', tasks } })
    }),
    http.post('/api/actions/team.trigger.create', async ({ request }) => {
      actionBodies.push({ path: '/api/actions/team.trigger.create', body: await request.json() as Record<string, unknown> })
      triggerCount += 1
      return HttpResponse.json({ data: { id: 'trigger-1' } })
    }),
  )
})
afterEach(() => { cleanup(); server.resetHandlers() })

it('persists a role template and team through HTTP, reloads member messages, and applies reader isolation', async () => {
  const view = render(<TeamHub sessionId="main" />)
  expect(await screen.findByText('研究助手')).toBeVisible()
  fireEvent.change(screen.getByLabelText('团队名称'), { target: { value: '研究评审组' } })
  fireEvent.click(screen.getByRole('button', { name: '保存角色模板' }))
  expect(await screen.findByText(/角色模板已保存/)).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '使用已保存模板创建团队' }))
  expect((await screen.findAllByText('研究员')).length).toBeGreaterThan(0)
  expect(screen.getByText('child-research')).toBeVisible()
  expect(actionBodies.find(item => item.path.endsWith('team.create'))?.body).toMatchObject({ sessionId: 'main', templateId: 'template-1' })

  fireEvent.change(screen.getByLabelText('发送团队内部消息'), { target: { value: '请开始评审' } })
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  expect(await screen.findByText('请开始评审')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '创建角色触发器' }))
  expect(await screen.findByText('deliverable_ready · active')).toBeVisible()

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
  await waitFor(() => expect(screen.getAllByText(/done · 100%/)).toHaveLength(2), { timeout: 5000 })
  expect(tasks.map(task => task.sessionId)).toEqual(['child-research', 'child-review'])
})
