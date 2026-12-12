import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { RightPanel, readInspCollapsed, saveInspCollapsed } from './library'
import type { Session, SessionSpecProjection } from '../types'

const session: Session = {
  id: 'work',
  parentId: 'main',
  title: '工作',
  createdAt: 100,
  archived: false,
  pinned: false,
}
const group = { total: 0, items: [], hasMore: false }
const projection: SessionSpecProjection = {
  sessionId: 'work',
  status: 'idle',
  goal: '核对采购',
  updatedAt: 100,
  revision: 4,
  inputs: [],
  constraints: [],
  tasks: { done: group, running: group, pending: group },
  pendingConfirmations: { total: 0 },
  deliverables: group,
}
const props = { session, projection, loading: false }
const counts = { all: 1, running: 0, pending: 0, failed: 0, done: 1 }

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  localStorage.clear()
})

it('宽屏三栏图标与选中面板一致，逐会话恢复收起记忆，零任务不能切换', () => {
  vi.stubGlobal('matchMedia', () => ({ matches: false }))
  const change = vi.fn()
  const view = render(<RightPanel {...props} onCollapsedChange={change} />)
  const nav = screen.getByRole('navigation', { name: '右栏导航' })
  const buttons = within(nav).getAllByRole('button')
  expect(buttons).toHaveLength(3)
  fireEvent.click(buttons[1])
  expect(buttons[0]).toHaveAttribute('aria-current', 'page')
  fireEvent.click(buttons[0])
  expect(change).toHaveBeenCalledWith(true)
  expect(readInspCollapsed('work')).toBe(true)
  const aside = screen.getByLabelText('会话右栏')
  expect(aside.querySelector('.insp-panel')).toHaveAttribute('hidden')
  fireEvent.click(buttons[2])
  expect(aside).toHaveAttribute('data-tab', 'deliverables')
  expect(readInspCollapsed('work')).toBe(false)
  saveInspCollapsed('other', true)
  view.rerender(<RightPanel {...props} session={{ ...session, id: 'other' }} counts={counts} />)
  expect(aside).toHaveAttribute('data-collapsed', 'true')
  fireEvent.click(buttons[1])
  expect(aside).toHaveAttribute('data-tab', 'tasks')
  expect(aside).toHaveAttribute('data-collapsed', 'false')
})

it('浏览器没有 matchMedia 时使用兼容的宽屏详情布局且仍可渲染面板', () => {
  vi.stubGlobal('matchMedia', undefined)
  render(<RightPanel {...props} counts={counts} detailTaskId="task-1" detailLoading />)
  const aside = screen.getByLabelText('会话右栏')
  expect(aside).toBeVisible()
  expect(aside).not.toHaveAttribute('data-drawer-open')
  expect(screen.getByRole('dialog', { name: '任务详情' })).toHaveAttribute('data-layout', 'overlay')
})

it('抽屉按会话记忆打开，随输入框大小调整下缘，并可从 Esc、遮罩或收起按钮关闭', () => {
  vi.stubGlobal('matchMedia', () => ({ matches: true }))
  const observe = vi.fn(),
    disconnect = vi.fn()
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe = observe
      disconnect = disconnect
    }
  )
  localStorage.setItem('simo.insp.collapsed.work', '0')
  const original = HTMLElement.prototype.getBoundingClientRect
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
    return this.classList.contains('composer') ? new DOMRect(0, 400, 500, 90) : original.call(this)
  })
  render(
    <>
      <div className="composer" />
      <RightPanel {...props} counts={counts} />
    </>
  )
  const aside = screen.getByLabelText('会话右栏')
  const nav = within(aside).getByRole('navigation', { name: '右栏导航' })
  expect(aside).toHaveAttribute('data-drawer-open', 'true')
  expect(aside.style.getPropertyValue('--insp-drawer-bottom')).toBe(innerHeight - 392 + 'px')
  expect(observe).toHaveBeenCalledWith(document.querySelector('.composer'))
  fireEvent.keyDown(window, { key: 'Escape' })
  expect(aside).not.toHaveAttribute('data-drawer-open')
  expect(disconnect).toHaveBeenCalled()
  fireEvent.click(within(nav).getByRole('button', { name: /任务/ }))
  expect(aside).toHaveAttribute('data-tab', 'tasks')
  fireEvent.click(aside.querySelector('.insp-drawer-scrim')!)
  expect(aside).not.toHaveAttribute('data-drawer-open')
  fireEvent.click(within(nav).getByRole('button', { name: '概览' }))
  fireEvent.click(within(aside).getByRole('button', { name: '收起右栏' }))
  expect(readInspCollapsed('work')).toBe(true)
})

it('远端面板指令在抽屉宽度打开指定面板，相同一条命令重绘不会重复切换', () => {
  vi.stubGlobal('matchMedia', () => ({ matches: true }))
  const onPanelCommandApplied = vi.fn()
  const onTabChange = vi.fn()
  const first = { revision: 2, tab: 'deliverables' as const }
  const renderPanel = (panelCommand?: { revision: number; tab: 'deliverables' }) => (
    <RightPanel {...props} {...{ onPanelCommandApplied, onTabChange, panelCommand }} />
  )
  const view = render(renderPanel())
  const aside = screen.getByLabelText('会话右栏')
  expect(aside).not.toHaveAttribute('data-drawer-open')
  view.rerender(renderPanel(first))
  expect(aside).toHaveAttribute('data-tab', 'deliverables')
  expect(aside).toHaveAttribute('data-drawer-open', 'true')
  expect(onTabChange).toHaveBeenCalledExactlyOnceWith('deliverables')
  expect(onPanelCommandApplied).toHaveBeenCalledExactlyOnceWith(2)
  view.rerender(renderPanel(first))
  expect(aside).toHaveAttribute('data-drawer-open', 'true')
  expect(onPanelCommandApplied).toHaveBeenCalledTimes(1)
  view.rerender(renderPanel({ ...first, revision: 3 }))
  expect(aside).not.toHaveAttribute('data-drawer-open')
  expect(onTabChange).toHaveBeenCalledTimes(1)
  expect(onPanelCommandApplied).toHaveBeenLastCalledWith(3)
})

it('分组分支支持首取错误、加载、空组，跳转目标来临时回到普通任务列表', () => {
  vi.stubGlobal('matchMedia', () => ({ matches: false }))
  const reload = vi.fn()
  const view = render(<RightPanel {...props} counts={counts} tab="tasks" projection={null} onRetry={reload} />)
  fireEvent.click(screen.getByRole('button', { name: '按执行状态分组' }))
  expect(screen.getByText('任务分组加载中…')).toBeVisible()
  view.rerender(
    <RightPanel {...props} counts={counts} tab="tasks" error="已断开" projection={null} onRetry={reload} />
  )
  expect(screen.getByRole('alert')).toHaveTextContent('已断开')
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  expect(reload).toHaveBeenCalledOnce()
  view.rerender(<RightPanel {...props} counts={counts} tab="tasks" />)
  const section = screen.getByRole('region', { name: '按执行状态分组' })
  for (const title of ['暂无已完成任务', '暂无进行中任务', '暂无未开始任务'])
    expect(within(section).getByText(title)).toBeVisible()
  view.rerender(<RightPanel {...props} counts={counts} tab="tasks" jumpTaskId="active" />)
  expect(screen.getByRole('button', { name: '按执行状态分组' })).toHaveAttribute('aria-pressed', 'false')
})

it('概览展示状态、修订号和输入约束，加载和空态不显示修订或待确认数', () => {
  vi.stubGlobal('matchMedia', () => ({ matches: false }))
  const retry = vi.fn()
  const active = { ...projection, status: 'active' as const, inputs: ['上月台账'], constraints: ['只读'], pendingConfirmations: { total: 2 } }
  const view = render(<RightPanel {...props} projection={active} />)
  const aside = within(screen.getByLabelText('会话右栏'))
  expect(aside.getByText('进行中', { exact: true })).toBeVisible()
  expect(aside.getByText('rev 4')).toBeVisible()
  expect(aside.getByText('待确认 2')).toBeVisible()
  expect(aside.getByText('核对采购')).toBeVisible()
  expect(aside.getByText('只读 · 上月台账')).toBeVisible()
  view.rerender(<RightPanel {...props} projection={null} loading />)
  expect(aside.getByText('右栏加载中…')).toBeVisible()
  expect(aside.queryByText('rev 4')).toBeNull()
  view.rerender(<RightPanel {...props} projection={null} error="暂不可用" onRetry={retry} />)
  expect(aside.getByRole('alert')).toHaveTextContent('暂不可用')
  fireEvent.click(aside.getByRole('button', { name: '重试' }))
  expect(retry).toHaveBeenCalledOnce()
  view.rerender(<RightPanel {...props} projection={null} />)
  expect(aside.getByText('暂无会话投影')).toBeVisible()
  expect(aside.queryByText(/^rev /)).toBeNull()
  expect(aside.queryByText(/^待确认 /)).toBeNull()
})

it('任务入口只为进行中任务展示角标，十个及以上保持单一 9+ 标记', () => {
  vi.stubGlobal('matchMedia', () => ({ matches: false }))
  const withRunningCount = (running: number) => (
    <RightPanel {...props} counts={{ all: 30, running, pending: 0, failed: 0, done: 30 - running }} />
  )
  const view = render(withRunningCount(0))
  const rail = within(screen.getByRole('navigation', { name: '右栏导航' }))
  expect(rail.getByRole('button', { name: '任务，0 个进行中' }).querySelector('.insp-badge')).toBeNull()
  view.rerender(withRunningCount(2))
  expect(rail.getByRole('button', { name: /任务.*2 个进行中/ }).querySelector('.insp-badge')).toHaveTextContent(/^2$/)
  for (const count of [10, 11]) {
    view.rerender(withRunningCount(count))
    const task = rail.getByRole('button', { name: /任务.*进行中/ })
    expect(task.querySelectorAll('.insp-badge')).toHaveLength(1)
    expect(task.querySelector('.insp-badge')).toHaveTextContent(/^9\+$/)
    expect(within(task).queryByText(String(count))).toBeNull()
  }
})
