// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { Message, Session, SessionSpecProjection, TaskPlan } from '../types'
import { MessageItem, OverviewContent } from './library'

const root: Session = { id: 'main', parentId: '', title: '主会话', createdAt: 1, archived: false, pinned: false }
const child: Session = { ...root, id: 'accounting', parentId: 'main', title: '财务' }
const group = { total: 0, items: [], hasMore: false }
const base: SessionSpecProjection = {
  sessionId: root.id,
  revision: 1,
  updatedAt: 1,
  status: 'draft',
  goal: null,
  inputs: [],
  constraints: [],
  tasks: { running: group, pending: group, done: group },
  pendingConfirmations: { total: 0 },
  deliverables: group,
}
const plan: TaskPlan = {
  id: 'p',
  sessionId: 'accounting',
  complexity: 'C2',
  status: 'pending',
  planSteps: ['核对预算', '整理报告'],
  taskCount: 1,
  childSessionCount: 0,
  taskIds: [],
  childSessionIds: [],
  createdAt: 0,
  attempt: 0,
}
const message: Message = {
  id: 'm',
  sessionId: child.id,
  role: 'agent',
  category: 'confirmation',
  text: '',
  at: 1,
  status: 'done',
}
const noop = async () => {}

afterEach(() => {
  cleanup()
  window.localStorage.clear()
  vi.useRealTimers()
})

it('确认卡从待确认的预计数量切换到服务端实际派生结果', () => {
  const confirm = vi.fn()
  const card = (taskPlan: TaskPlan, readOnly = false) => (
    <MessageItem
      message={{ ...message, taskPlan }}
      readOnly={readOnly}
      taskInfo={{ onConfirmPlan: confirm }}
      onCardAction={noop}
    />
  )
  const view = render(card(plan))
  expect(screen.getByText(/将创建 1 个任务、0 个子会话/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '确认执行' }))
  expect(confirm).toHaveBeenCalledOnce()
  view.rerender(
    card({ ...plan, status: 'confirmed', childSessionCount: 1, taskIds: ['one'], childSessionIds: [] })
  )
  expect(screen.getByText('已确认，已生成 1 个任务，关联 0 个子会话。')).toBeTruthy()
  expect(screen.queryByText(/将创建/)).toBeNull()
  expect(screen.queryByRole('button', { name: '确认执行' })).toBeNull()
  view.rerender(
    card({ ...plan, complexity: 'C3', status: 'confirmed', taskIds: ['one'], childSessionIds: ['branch'] })
  )
  expect(screen.getByText('已确认，已生成 1 个任务，关联 1 个子会话。')).toBeTruthy()
  view.rerender(card({ ...plan, status: 'rejected', rejectedReason: '超出范围' }))
  expect(screen.getByText(/未创建任何任务或子会话（超出范围）/)).toBeTruthy()
  view.rerender(card(plan, true))
  expect(screen.queryByRole('button', { name: '拒绝' })).toBeNull()
})

it('缺少旧版确认结果的方案只显示已确认', () => {
  const legacy = { ...plan, status: 'confirmed', taskIds: undefined } as unknown as TaskPlan
  render(<MessageItem message={{ ...message, taskPlan: legacy }} onCardAction={noop} />)
  expect(screen.getByText('已确认。')).toBeTruthy()
})

it('任务行和计数不同步时不显示错误空态，两个子会话中只加载一个时仍先展开', () => {
  const onOpen = vi.fn(),
    jump = vi.fn()
  const props = {
    session: root,
    loading: false,
    onOpenChildSession: onOpen,
    onJumpTasks: jump,
    childSessions: [child],
  }
  const snapshot = { ...base, childSessionCount: 2, childSessionIds: [child.id, 'other'] }
  const view = render(
    <OverviewContent
      {...props}
      projection={snapshot}
      counts={{ all: 1, done: 1, running: 0, pending: 0, failed: 0 }}
    />
  )
  expect(screen.queryByText('本会话还没有任务。')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: '还有 1 个' }))
  expect(jump).toHaveBeenCalledOnce()
  fireEvent.click(screen.getByRole('button', { name: '含 2 个子会话' }))
  expect(onOpen).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: /财务.*进入/ }))
  expect(onOpen).toHaveBeenCalledWith(child.id)
  view.rerender(<OverviewContent {...props} projection={{ ...snapshot, childSessionCount: 1 }} />)
  expect(screen.getByText('本会话还没有任务。')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '含 1 个子会话' }))
  expect(onOpen).toHaveBeenCalledTimes(2)
})

it('11 个任务在概览显示前两项，其余 9 个可进入任务页', () => {
  const items = ['一', '二', '三'].map((title, i) => ({
    id: String(i),
    title,
    state: 'running',
    updatedAt: 100 - i,
    messageId: 'm' + i,
  }))
  const snapshot = { ...base, tasks: { ...base.tasks, running: { total: 11, items, hasMore: true } } }
  const jump = vi.fn(),
    locate = vi.fn()
  render(
    <OverviewContent
      session={root}
      projection={snapshot}
      loading={false}
      onJumpTasks={jump}
      onTaskClick={locate}
    />
  )
  const tasks = within(document.querySelector<HTMLElement>('[data-block="tasks"]')!)
  expect(tasks.queryByText('三')).toBeNull()
  fireEvent.click(tasks.getByText('二'))
  expect(locate).toHaveBeenCalledWith({ id: '1', title: '二', messageId: 'm1' })
  fireEvent.click(tasks.getByRole('button', { name: '还有 9 个' }))
  expect(jump).toHaveBeenCalledWith('2')
})

it('未确认的方案 30 分钟后提示，12 小时后概览和方案都显示超时，始终等待用户操作', () => {
  vi.useFakeTimers()
  const createdAt = Date.UTC(2026, 0, 1)
  vi.setSystemTime(createdAt)
  const approve = vi.fn()
  function layout(pending: boolean) {
    return (
      <>
        <OverviewContent
          session={root}
          projection={{ ...base, oldestPendingPlanAt: pending ? createdAt : undefined }}
          loading={false}
        />
        <MessageItem
          message={{ ...message, taskPlan: { ...plan, createdAt, status: pending ? 'pending' : 'rejected' } }}
          taskInfo={{ onConfirmPlan: approve }}
          onCardAction={noop}
        />
      </>
    )
  }
  const view = render(layout(true))
  act(() => vi.advanceTimersByTime(30 * 60_000))
  expect(screen.getByText(/已等待 30 分钟/)).toBeTruthy()
  expect(screen.queryByText('待确认超时')).toBeNull()
  act(() => vi.advanceTimersByTime((12 * 60 - 30) * 60_000))
  expect(screen.getByText('待确认超时')).toBeTruthy()
  expect(screen.getByText(/待确认超时（超过 12 小时）/)).toBeTruthy()
  expect(approve).not.toHaveBeenCalled()
  view.rerender(layout(false))
  expect(screen.queryByText('待确认超时')).toBeNull()
})
