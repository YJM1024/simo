import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, expect, it, vi } from 'vitest'
import { TeamHub } from './TeamHub'

const api = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../api', () => ({ request: api.request }))

beforeEach(() => {
  window.sessionStorage.clear()
  api.request.mockReset().mockImplementation(async (path: string) => {
    if (path === '/api/agents') return { agents: [{ id: 'writer', name: '写作助手', model: 'model-a' }] }
    if (path === '/api/sessions/main/team') return { team: null, members: [] }
    if (path === '/api/team?sessionId=main') return { members: [] }
    if (path.startsWith('/api/team?sessionId=')) return { members: [] }
    throw new Error(`unexpected ${path}`)
  })
})

it('loads the real roster and labels the empty team state without inventing members', async () => {
  render(<TeamHub sessionId="main" />)
  expect(await screen.findByText('写作助手')).toBeTruthy()
  expect(screen.getByText('model-a')).toBeTruthy()
  expect(screen.getByText('当前会话还没有团队。主会话可以保持为空。')).toBeTruthy()
  expect(screen.queryByRole('list', { name: '团队成员' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  await waitFor(() => expect(api.request).toHaveBeenCalledTimes(6))
})

it('creates a named team with child-session members then reloads the saved projection', async () => {
  let stored = false
  api.request.mockImplementation(async (path: string, init?: RequestInit) => {
    if (path === '/api/agents') return { agents: [{ id: 'writer', name: '写作助手' }] }
    if (path === '/api/actions/team.create') {
      expect(JSON.parse(String(init?.body))).toMatchObject({ sessionId: 'main', name: '评审组' })
      stored = true
      return { data: {} }
    }
    if (path === '/api/team?sessionId=main') return { members: [] }
    if (path.startsWith('/api/team?sessionId=')) return { members: [] }
    if (path === '/api/sessions/main/team' && stored) return { team: { id: 'team-1', name: '评审组', leadSessionId: 'main', status: 'active' }, members: [{ id: 'member-1', sessionId: 'child-1', roleKey: 'member-1', agentId: 'agent:writer', name: '研究员', status: 'active' }, { id: 'member-2', sessionId: 'child-2', roleKey: 'member-2', agentId: 'agent:writer', name: '工程师', status: 'active' }] }
    if (path === '/api/sessions/main/team') return { team: null, members: [] }
    if (path === '/api/team?sessionId=main') return { members: [] }
    throw new Error(`unexpected ${path}`)
  })
  render(<TeamHub sessionId="main" />)
  fireEvent.change(await screen.findByLabelText('团队名称'), { target: { value: '评审组' } })
  fireEvent.click(screen.getByRole('button', { name: '创建团队与子会话' }))
  expect(await screen.findByText('评审组', { selector: 'strong' })).toBeTruthy()
  expect(screen.getByText('child-1')).toBeTruthy()
  expect(screen.getByText('child-2')).toBeTruthy()
  expect(screen.getByRole('status').textContent).toContain('已创建并保存')
})

it('shows API failure and retries without losing the roster entry', async () => {
  api.request.mockImplementationOnce(async () => { throw new Error('服务暂不可用') })
  render(<TeamHub sessionId="main" />)
  expect(await screen.findByRole('alert')).toHaveTextContent('服务暂不可用')
  api.request.mockImplementation(async (path: string) => path === '/api/agents' ? { agents: [{ id: 'writer', name: '写作助手' }] } : path.startsWith('/api/sessions/') ? { team: null, members: [] } : { members: [] })
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  await waitFor(() => expect(screen.getByText('写作助手')).toBeTruthy())
  expect(screen.queryByRole('alert')).toBeNull()
})

it('saves a role template, applies it, sends a member message, and registers a trigger', async () => {
  let teamExists = false
  let triggerExists = false
  let messageSent = false
  api.request.mockImplementation(async (path: string, init?: RequestInit) => {
    if (path === '/api/agents') return { agents: [{ id: 'writer', name: '写作助手' }, { id: 'builder', name: '工程师' }] }
    if (path === '/api/actions/team.template.upsert') {
      expect(JSON.parse(String(init?.body)).roles).toHaveLength(2)
      return { data: { id: 'template-1' } }
    }
    if (path === '/api/actions/team.create') {
      expect(JSON.parse(String(init?.body))).toMatchObject({ sessionId: 'main', templateId: 'template-1' })
      teamExists = true
      return { data: {} }
    }
    if (path === '/api/sessions/main/team') return teamExists ? { team: { id: 'team-1', name: '模板组', leadSessionId: 'main', status: 'active' }, members: [
      { id: 'm1', sessionId: 'child-1', roleKey: 'researcher', agentId: 'agent:writer', name: '研究员', status: 'active' },
      { id: 'm2', sessionId: 'child-2', roleKey: 'builder', agentId: 'agent:builder', name: '工程师', status: 'active' },
    ] } : { team: null, members: [] }
    if (path === '/api/team?sessionId=main') return { members: teamExists ? [{ agentId: 'writer', name: '研究员', role: 'session', status: 'active', progress: 0, sessionId: 'child-1' }, { agentId: 'builder', name: '工程师', role: 'session', status: 'active', progress: 0, sessionId: 'child-2' }] : [] }
    if (path.startsWith('/api/team?sessionId=')) return { members: [] }
    if (path === '/api/teams/team-1/triggers') return { triggers: triggerExists ? [{ id: 'trigger-1', fromMemberId: 'm1', toMemberId: 'm2', status: 'active', onEvent: 'deliverable_ready', retryCount: 0, maxRetries: 2 }] : [] }
    if (path === '/api/teams/team-1/messages?sessionId=main') return { messages: messageSent ? [{ id: 'msg-1', fromSessionId: 'child-1', toSessionId: 'child-2', payload: { content: '请开始评审' }, status: 'delivered', createdAt: 1 }] : [] }
    if (path === '/api/actions/team.message.send') { messageSent = true; return { data: { status: 'delivered' } } }
    if (path === '/api/actions/team.trigger.create') { triggerExists = true; return { data: { id: 'trigger-1' } } }
    throw new Error(`unexpected ${path}`)
  })
  render(<TeamHub sessionId="main" />)
  fireEvent.change(await screen.findByLabelText('团队名称'), { target: { value: '模板组' } })
  fireEvent.click(screen.getByRole('button', { name: '保存角色模板' }))
  expect(await screen.findByText(/角色模板已保存/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '使用已保存模板创建团队' }))
  expect(await screen.findByRole('heading', { name: '角色触发器' })).toBeTruthy()
  fireEvent.change(screen.getByLabelText('发送团队内部消息'), { target: { value: '请开始评审' } })
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  await waitFor(() => expect(messageSent).toBe(true))
  expect(await screen.findByText('请开始评审')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '创建角色触发器' }))
  await waitFor(() => expect(triggerExists).toBe(true))
  expect(await screen.findByText('deliverable_ready · active')).toBeTruthy()
  expect(screen.getAllByText(/子会话/).length).toBeGreaterThan(0)
})

it('keeps failures visible for team creation, template save, message delivery, and trigger registration', async () => {
  let teamExists = false
  api.request.mockImplementation(async (path: string) => {
    if (path === '/api/agents') return { agents: [{ id: 'writer', name: '写作助手' }] }
    if (path === '/api/sessions/main/team') return teamExists ? { team: { id: 'team-1', name: '评审组', leadSessionId: 'main', status: 'active' }, members: [
      { id: 'm1', sessionId: 'c1', roleKey: 'reviewer', agentId: 'writer', name: '评审员', status: 'active' },
      { id: 'm2', sessionId: 'c2', roleKey: 'writer', agentId: 'writer', name: '作者', status: 'active' },
    ] } : { team: null, members: [] }
    if (path === '/api/team?sessionId=main') return { members: [] }
    if (path.startsWith('/api/team?sessionId=')) return { members: [] }
    if (path === '/api/teams/team-1/triggers') return { triggers: [] }
    if (path === '/api/teams/team-1/messages?sessionId=main') return { messages: [] }
    if (path === '/api/actions/team.create') { throw new Error('创建服务暂不可用') }
    if (path === '/api/actions/team.template.upsert') return { data: {} }
    if (path === '/api/actions/team.message.send') throw new Error('成员消息暂不可用')
    if (path === '/api/actions/team.trigger.create') throw new Error('触发器存储暂不可用')
    throw new Error(`unexpected ${path}`)
  })
  render(<TeamHub sessionId="main" />)
  await screen.findByText('当前会话还没有团队。主会话可以保持为空。')
  fireEvent.click(screen.getByRole('button', { name: '创建团队与子会话' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('创建服务暂不可用')
  fireEvent.click(screen.getByRole('button', { name: '保存角色模板' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('模板已保存但没有返回模板编号')
  api.request.mockImplementation(async (path: string) => {
    if (path === '/api/agents') return { agents: [] }
    if (path === '/api/sessions/main/team') return teamExists ? { team: { id: 'team-1', name: '评审组', leadSessionId: 'main', status: 'active' }, members: [
      { id: 'm1', sessionId: 'c1', roleKey: 'reviewer', agentId: 'writer', name: '评审员', status: 'active' },
      { id: 'm2', sessionId: 'c2', roleKey: 'writer', agentId: 'writer', name: '作者', status: 'active' },
    ] } : { team: null, members: [] }
    if (path === '/api/team?sessionId=main') return { members: [] }
    if (path.startsWith('/api/team?sessionId=')) return { members: [] }
    if (path === '/api/actions/team.create') { teamExists = true; return { data: {} } }
    if (path === '/api/teams/team-1/triggers') return { triggers: [] }
    if (path === '/api/teams/team-1/messages?sessionId=main') return { messages: [] }
    if (path === '/api/actions/team.message.send') throw new Error('成员消息暂不可用')
    if (path === '/api/actions/team.trigger.create') throw new Error('触发器存储暂不可用')
    throw new Error(`unexpected ${path}`)
  })
  fireEvent.click(screen.getByRole('button', { name: '创建团队与子会话' }))
  await screen.findByRole('heading', { name: '角色触发器' })
  fireEvent.change(screen.getByLabelText('发送团队内部消息'), { target: { value: '复核' } })
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('成员消息暂不可用')
  fireEvent.click(screen.getByRole('button', { name: '创建角色触发器' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('触发器存储暂不可用')
})
