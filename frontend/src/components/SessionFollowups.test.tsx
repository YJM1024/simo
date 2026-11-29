import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { request } from '../api'
import { SessionFollowups } from './SessionFollowups'
vi.mock('../api', () => ({ request: vi.fn() }))
afterEach(() => {
  cleanup()
  vi.mocked(request).mockReset()
})

it('读取失败可重试；待审批和拒绝只标记在来源，完成后跳转用真实任务 ID', async () => {
  const data = {
    id: 'r',
    sourceSessionId: 'work',
    sourceMessageId: 'original',
    sourceTaskId: 'running',
    childSessionId: 'branch',
    taskId: 'verify',
    title: '凭证核对',
    summary: '仅此分支',
    status: 'active',
  }
  vi.mocked(request)
    .mockRejectedValueOnce(new Error('临时离线'))
    .mockResolvedValueOnce({
      followups: [
        data,
        {
          ...data,
          id: 'p',
          title: '及早核查',
          status: 'pending',
          childSessionId: '',
          taskId: '',
          sourceTaskId: '',
          sourceMessageId: '',
        },
        {
          ...data,
          id: 'r2',
          title: '额外事项',
          status: 'rejected',
          childSessionId: '',
          taskId: '',
          sourceTaskId: '',
          sourceMessageId: '',
        },
      ],
    })
  const navigate = vi.fn()
  render(<SessionFollowups sessionId="work" revision={0} onNavigate={navigate} />)
  expect(await screen.findByRole('alert')).toHaveTextContent('临时离线')
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  expect(await screen.findByText('凭证核对')).toBeVisible()
  expect(screen.getByText('及早核查').parentElement).toHaveTextContent('待确认')
  expect(screen.getByText('额外事项').parentElement).toHaveTextContent('已拒绝')
  fireEvent.click(screen.getByRole('button', { name: '来源消息' }))
  fireEvent.click(screen.getByRole('button', { name: '来源任务' }))
  fireEvent.click(screen.getByRole('button', { name: '跟进任务' }))
  expect(navigate.mock.calls.map((args) => args[0])).toEqual([
    { sessionId: 'work', messageId: 'original' },
    { sessionId: 'work', taskId: 'running' },
    { sessionId: 'branch', taskId: 'verify' },
  ])
})

it('分支无新任务时不链接到本会话自身，换会话取消上一笔读取', async () => {
  const relation = { id: 'r', sourceSessionId: 'work', childSessionId: 'b', title: '跟进', status: 'active' }
  vi.mocked(request)
    .mockResolvedValueOnce({ followups: [relation] })
    .mockResolvedValueOnce({ followups: [relation] })
  const navigate = vi.fn()
  const view = render(<SessionFollowups sessionId="b" revision={1} onNavigate={navigate} />)
  await screen.findByText('跟进')
  expect(screen.queryByRole('button', { name: '跟进会话' })).toBeNull()
  const firstSignal = vi.mocked(request).mock.calls[0][1]?.signal
  view.rerender(<SessionFollowups key="work" sessionId="work" revision={1} onNavigate={navigate} />)
  fireEvent.click(await screen.findByRole('button', { name: '跟进会话' }))
  expect(navigate).toHaveBeenCalledWith({ sessionId: 'b', taskId: undefined })
  expect(firstSignal?.aborted).toBe(true)
})
