import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { Message, TaskDetailPayload, TaskFile, TaskGraphPayload, TaskView } from '../types'
import {
  DeliverablesTab,
  TaskDetailLayer,
  TaskGraphDialog,
  TaskMessageCard,
  TaskSummaryCard,
  TasksTab,
  stepTicks,
} from './tasks'

const task: TaskView = {
  id: 'verify',
  sessionId: 'billing',
  title: '核对票款',
  status: 'running',
  displayStatus: 'running',
  mode: 'plan',
  createdAt: 1,
  updatedAt: 1,
  progress: 40,
  attempt: 2,
  steps: [
    { id: 'one', title: '收集', status: 'done' },
    { id: 'two', title: '对齐', status: 'running' },
  ],
}
const message: Message = {
  id: 'msg',
  sessionId: 'billing',
  role: 'agent',
  text: '正在准备任务',
  taskId: task.id,
  at: 1,
  status: 'done',
}
const file: TaskFile = {
  id: 'f',
  name: '票款表.tsv',
  mime: 'text/plain',
  size: 2048,
  createdAt: 1,
  typeBadge: 'sheet',
}
const counts = { all: 4, running: 1, pending: 1, failed: 1, done: 1 }
afterEach(cleanup)

it('任务列表区分加载、筛选空、会话空、失败重试、分页；重复点击同一筛选仍回顶', () => {
  const onFilterChange = vi.fn(),
    onOpenTask = vi.fn(),
    onLoadMore = vi.fn(),
    onRetry = vi.fn()
  const props = {
    tasks: [],
    counts,
    filter: 'all' as const,
    loading: true,
    onFilterChange,
    onOpenTask,
    onLoadMore,
    onRetry,
  }
  const view = render(
    <div id="insp-panel">
      <TasksTab {...props} />
    </div>
  )
  expect(screen.getByLabelText('任务加载中')).toBeVisible()
  view.rerender(
    <div id="insp-panel">
      <TasksTab {...props} loading={false} />
    </div>
  )
  expect(screen.getByText('本会话还没有任务')).toBeVisible()
  view.rerender(
    <div id="insp-panel">
      <TasksTab {...props} filter="done" loading={false} />
    </div>
  )
  expect(screen.getByText('没有符合条件的任务')).toBeVisible()
  const scroller = document.getElementById('insp-panel')!
  scroller.scrollTop = 105
  fireEvent.click(screen.getByRole('button', { name: '已完成 1', pressed: true }))
  expect(onFilterChange).toHaveBeenCalledWith('done')
  expect(scroller.scrollTop).toBe(0)
  view.rerender(
    <div id="insp-panel">
      <TasksTab {...props} error="服务离线" />
    </div>
  )
  fireEvent.click(within(screen.getByRole('alert')).getByRole('button', { name: '重试' }))
  expect(onRetry).toHaveBeenCalledOnce()
  const pending = { ...task, waitingReason: 'confirmation', artifacts: [{ id: 'a' }] }
  view.rerender(
    <div id="insp-panel">
      <TasksTab {...props} tasks={[pending]} jumpTaskId={pending.id} hasMore loading={false} />
    </div>
  )
  const card = screen.getByRole('button', { name: /核对票款/ })
  expect(card).toHaveFocus()
  expect(card).toHaveTextContent('40%')
  expect(card).toHaveTextContent('等待确认')
  expect(card).toHaveTextContent('已完成 1/2 步')
  expect(card).toHaveTextContent('产出 1 个')
  fireEvent.click(card)
  expect(onOpenTask).toHaveBeenCalledWith(pending)
  fireEvent.click(screen.getByRole('button', { name: '加载更多' }))
  expect(onLoadMore).toHaveBeenCalledOnce()
})

it('12 个相邻状态分组上限保留失败优先级，完成和跳过都显示为已结束', () => {
  const statuses = [
    'done',
    'skipped',
    'running',
    'failed',
    'running',
    'done',
    'pending',
    'done',
    ...Array(6).fill('done'),
  ]
  expect(stepTicks(statuses.map((status) => ({ status })))).toEqual([
    'done',
    'failed',
    'running',
    'idle',
    'done',
    'done',
    'done',
  ])
  expect(stepTicks([])).toEqual([])
})

it('消息卡区分确认/取消和额度恢复，祖先只读模式只保留查看详情入口', () => {
  const props = { message, onOpen: vi.fn(), onConfirm: vi.fn(), onCancel: vi.fn(), onResume: vi.fn() }
  const view = render(<TaskMessageCard {...props} task={{ ...task, waitingReason: 'confirmation' }} />)
  fireEvent.click(screen.getByRole('button', { name: '确认' }))
  fireEvent.click(screen.getByRole('button', { name: '取消' }))
  expect(props.onConfirm).toHaveBeenCalledOnce()
  expect(props.onCancel).toHaveBeenCalledOnce()
  view.rerender(<TaskMessageCard {...props} task={{ ...task, waitingReason: 'resource' }} busy error="等待审批" />)
  expect(screen.getByRole('alert')).toHaveTextContent('等待审批')
  expect(screen.getByRole('button', { name: '处理中…' })).toBeDisabled()
  view.rerender(<TaskMessageCard {...props} task={{ ...task, waitingReason: 'resource' }} />)
  fireEvent.click(screen.getByRole('button', { name: '恢复' }))
  expect(props.onResume).toHaveBeenCalledOnce()
  view.rerender(<TaskMessageCard {...props} task={{ ...task, waitingReason: 'resource' }} readOnly />)
  expect(screen.getAllByRole('button')).toHaveLength(1)
  fireEvent.click(screen.getByRole('button', { name: '查看任务：核对票款' }))
  expect(props.onOpen).toHaveBeenCalledOnce()
})

it('批量消息只显示 10 项、展开后最多 100 项，选择某一项只进入该任务', () => {
  const tasks = Array.from({ length: 102 }, (_, i) => ({ ...task, id: 't' + i, title: '核对行' + i }))
  const props = {
    message: { ...message, batchId: 'batch' },
    tasks,
    total: 102,
    onOpen: vi.fn(),
    onOpenTask: vi.fn(),
    onToggle: vi.fn(),
    onRetry: vi.fn(),
  }
  const view = render(<TaskSummaryCard {...props} error="网络失败" />)
  expect(screen.getAllByRole('listitem')).toHaveLength(10)
  fireEvent.click(screen.getByRole('button', { name: '还有 92 条' }))
  expect(props.onToggle).toHaveBeenCalledOnce()
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  expect(props.onRetry).toHaveBeenCalledOnce()
  view.rerender(<TaskSummaryCard {...props} expanded />)
  expect(screen.getAllByRole('listitem')).toHaveLength(100)
  fireEvent.click(screen.getByRole('button', { name: '查看任务：核对行99' }))
  expect(props.onOpenTask).toHaveBeenCalledWith(tasks[99])
  expect(props.onOpen).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: '已创建 102 个任务' }))
  expect(props.onOpen).toHaveBeenCalledOnce()
  fireEvent.click(screen.getByRole('button', { name: '收起' }))
  expect(props.onToggle).toHaveBeenCalledTimes(2)
})

it('交付物显示真实失败状态及可下载文件、入口带准确任务/文件，零文件失败不虚构失败步骤', () => {
  const props = { onOpenTask: vi.fn(), onOpenFile: vi.fn(), onLoadMore: vi.fn(), onRetry: vi.fn() }
  const groups = [
    { taskId: 'failed', taskTitle: '下载数据', taskStatus: 'failed', files: [] },
    { taskId: 'active', taskTitle: '读取数据', taskStatus: 'running', files: [] },
    { taskId: 'done', taskTitle: '报告', taskStatus: 'done', files: [file] },
  ]
  const view = render(<DeliverablesTab {...props} groups={[]} loading />)
  expect(screen.getByLabelText('交付物加载中')).toBeVisible()
  view.rerender(<DeliverablesTab {...props} groups={[]} loading={false} />)
  expect(screen.getByText('本会话还没有交付物')).toBeVisible()
  view.rerender(<DeliverablesTab {...props} groups={[]} error="无法读取" loading={false} />)
  fireEvent.click(within(screen.getByRole('alert')).getByRole('button', { name: '重试' }))
  expect(props.onRetry).toHaveBeenCalledOnce()
  view.rerender(<DeliverablesTab {...props} groups={groups} total={3} fileCount={1} loading={false} hasMore />)
  expect(screen.getByText('共 3 个任务 · 1 个文件')).toBeVisible()
  expect(screen.getByText('任务已失败，没有可交付文件。')).toBeVisible()
  expect(screen.getByText('还没有生成文件')).toBeVisible()
  expect(screen.queryByText(/写入初稿/)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: '报告' }))
  fireEvent.click(screen.getByRole('button', { name: '下载 票款表.tsv' }))
  fireEvent.click(screen.getByRole('button', { name: '加载更多' }))
  expect(props.onOpenTask).toHaveBeenCalledWith('done')
  expect(props.onOpenFile).toHaveBeenCalledWith(file)
  expect(props.onLoadMore).toHaveBeenCalledOnce()
  expect(screen.getByText(/2.0 KB$/)).toBeVisible()
})

it('详情显示实际预算、启动上下文和来源，保留用户展开的历史步骤与长轨迹直到切换任务', () => {
  const detail: TaskDetailPayload = {
    task: { ...task, waitingReason: 'resource' },
    steps: [
      { id: 'one', seq: 1, title: '收集', status: 'done', summary: '已归集', traceCount: 1 },
      { id: 'two', seq: 2, title: '核验', status: 'running', traceCount: 1 },
      { id: 'three', seq: 3, title: '提交', status: 'pending', traceCount: 0 },
    ],
    traces: [
      { stepId: 'one', at: 3, seq: 1, category: 'action', tool: '归集', text: '长轨迹'.repeat(50) },
      { stepId: 'two', at: 4, seq: 2, category: 'observe', text: '正在核验' },
    ],
    tracesHasMore: false,
    deliverables: [file],
    context: { goal: '完成清点', inputs: ['账本'], constraints: ['人民币'], historyCount: 3 },
    budget: { usedTokens: 11, maxTokens: 100, usedSteps: 1, maxSteps: 3 },
  }
  const props = {
    open: true,
    detail,
    loading: false,
    sourceSessionTitle: '核账室',
    onClose: vi.fn(),
    onResume: vi.fn(),
    onOpenFile: vi.fn(),
  }
  const view = render(<TaskDetailLayer {...props} />)
  const dialog = within(screen.getByRole('dialog'))
  expect(dialog.getByText(/核账室/)).toBeVisible()
  expect(dialog.getByText(/恢复后从第 2 步「核验」继续/)).toBeVisible()
  expect(dialog.getByText('账本')).toBeVisible()
  expect(dialog.getByText('人民币')).toBeVisible()
  expect(dialog.getByText('已用 11/100 tokens · 1/3 步')).toBeVisible()
  expect(dialog.getByRole('button', { name: /核验/ })).toHaveAttribute('aria-expanded', 'true')
  expect(dialog.queryByRole('button', { name: /提交/ })).toBeNull()
  fireEvent.click(dialog.getByRole('button', { name: /收集/ }))
  expect(dialog.getByText('已归集')).toBeVisible()
  fireEvent.click(dialog.getByRole('button', { name: '展开' }))
  view.rerender(<TaskDetailLayer {...props} detail={{ ...detail, task: { ...detail.task, progress: 77 } }} />)
  expect(dialog.getByText('已归集')).toBeVisible()
  expect(dialog.getByRole('button', { name: '收起' })).toHaveAttribute('aria-expanded', 'true')
  fireEvent.click(dialog.getByRole('button', { name: '恢复任务' }))
  fireEvent.click(dialog.getByRole('button', { name: '打开 票款表.tsv' }))
  expect(props.onResume).toHaveBeenCalledOnce()
  expect(props.onOpenFile).toHaveBeenCalledWith(file)
  fireEvent.keyDown(window, { key: 'Escape' })
  expect(props.onClose).toHaveBeenCalledOnce()
})

it('详情预算未知时不伪报0，旧任务响应不串入当前任务，真实零值仍显示', () => {
  const other: TaskDetailPayload = {
    task: { ...task, id: 'previous-task' }, steps: [], traces: [], tracesHasMore: false,
    deliverables: [], budget: { usedTokens: 13, maxTokens: 10, usedSteps: 0, maxSteps: 8 },
  }
  const props = { open: true, detail: null, fallbackTask: task, loading: true, onClose: vi.fn() }
  const view = render(<TaskDetailLayer {...props} />)
  let dialog = within(screen.getByRole('dialog'))
  expect(dialog.getByText('预算信息加载中…')).toBeVisible()
  expect(dialog.queryByText(/已用 0\/0 tokens/)).toBeNull()

  view.rerender(<TaskDetailLayer {...props} detail={other} />)
  dialog = within(screen.getByRole('dialog'))
  expect(dialog.getByText('预算信息加载中…')).toBeVisible()
  expect(dialog.queryByText('已用 13/10 tokens · 0/8 步')).toBeNull()

  const otherSession: TaskDetailPayload = {
    ...other, task: { ...task, sessionId: 'other-session' },
  }
  view.rerender(<TaskDetailLayer {...props} detail={otherSession} />)
  dialog = within(screen.getByRole('dialog'))
  expect(dialog.getByText('预算信息加载中…')).toBeVisible()
  expect(dialog.queryByText('已用 13/10 tokens · 0/8 步')).toBeNull()

  view.rerender(<TaskDetailLayer {...props} loading={false} error="预算读取失败" />)
  expect(within(screen.getByRole('dialog')).getByText('预算信息暂不可用')).toBeVisible()

  const zeroBudget: TaskDetailPayload = {
    task, steps: [], traces: [], tracesHasMore: false, deliverables: [],
    budget: { usedTokens: 0, maxTokens: 0, usedSteps: 0, maxSteps: 0 },
  }
  view.rerender(<TaskDetailLayer {...props} loading={false} detail={zeroBudget} />)
  expect(within(screen.getByRole('dialog')).getByText('已用 0/0 tokens · 0/0 步')).toBeVisible()
})

it('21 个图节点依赖层按四个一行换行，失败边标虚线，点击跳到具体任务，空图与失败可恢复', () => {
  const nodes = Array.from({ length: 21 }, (_, i) => ({ ...task, id: 'n' + i, title: '节点' + i }))
  nodes[0] = { ...nodes[0], status: 'failed', displayStatus: 'failed' }
  const graph: TaskGraphPayload = {
    nodes,
    edges: [
      { from: 'n0', to: 'n5' },
      { from: 'n5', to: 'n6' },
    ],
    layers: [
      { index: 1, nodeIds: nodes.slice(5).map((n) => n.id) },
      { index: 0, nodeIds: nodes.slice(0, 5).map((n) => n.id) },
    ],
    total: 21,
  }
  const props = { open: true, loading: false, onClose: vi.fn(), onRetry: vi.fn(), onOpenTask: vi.fn() }
  const view = render(<TaskGraphDialog {...props} graph={graph} />)
  const positions = nodes.map((n) => screen.getByText(n.title).closest('button')!.style.top)
  expect(new Set(positions.slice(0, 4)).size).toBe(1)
  expect(parseInt(positions[4])).toBeGreaterThan(parseInt(positions[0]))
  expect(parseInt(positions[5])).toBeGreaterThan(parseInt(positions[4]))
  expect(document.querySelector('[data-from="n0"]')).toHaveAttribute('data-style', 'dashed')
  expect(document.querySelector('[data-from="n5"]')).toHaveAttribute('data-style', 'solid')
  fireEvent.click(screen.getByText('节点19'))
  expect(props.onClose).toHaveBeenCalledOnce()
  expect(props.onOpenTask).toHaveBeenCalledWith('n19')
  view.rerender(<TaskGraphDialog {...props} graph={{ nodes: [], edges: [], layers: [], total: 0 }} />)
  expect(screen.getByText('本会话还没有任务')).toBeVisible()
  view.rerender(<TaskGraphDialog {...props} graph={null} error="请求失败" />)
  fireEvent.click(within(screen.getByRole('alert')).getByRole('button', { name: '重试' }))
  expect(props.onRetry).toHaveBeenCalledOnce()
  fireEvent.keyDown(window, { key: 'Escape' })
  expect(props.onClose).toHaveBeenCalledTimes(2)
})

it('边做边想轨迹按时间呈现，早页加载失败可重试，补页和新轨迹同时出现时保持游标与数量', async () => {
  const traces = (start: number, total: number) =>
    Array.from({ length: total }, (_, index) => ({
      seq: start + index,
      at: start + index,
      text: '凭证' + (start + index),
      category: 'action' as const,
      tool: '查凭证',
    }))
  const detail: TaskDetailPayload = {
    task: { ...task, mode: 'explore' },
    steps: [],
    traces: traces(241, 200).reverse(),
    tracesHasMore: true,
    deliverables: [],
  }
  const fetchPage = vi
    .fn()
    .mockRejectedValueOnce(new Error('轨迹超时'))
    .mockResolvedValueOnce({ traces: traces(41, 200), tracesHasMore: true })
    .mockResolvedValueOnce({ traces: traces(1, 40), tracesHasMore: false })
  render(<TaskDetailLayer open loading={false} detail={detail} onLoadEarlier={fetchPage} onClose={vi.fn()} />)
  const dialog = within(screen.getByRole('dialog'))
  expect(dialog.getAllByRole('listitem')[0]).toHaveTextContent('凭证241')
  expect(dialog.getAllByRole('listitem')[199]).toHaveTextContent('凭证440')
  const load = () => dialog.getByRole('button', { name: '加载更早轨迹' })
  fireEvent.click(load())
  expect(await dialog.findByRole('alert')).toHaveTextContent('轨迹超时')
  fireEvent.click(load())
  expect(await dialog.findByText('凭证41')).toBeVisible()
  fireEvent.click(load())
  expect(await dialog.findByText('凭证1')).toBeVisible()
  expect(dialog.getAllByRole('listitem')).toHaveLength(440)
  expect(fetchPage.mock.calls).toEqual([[241], [241], [41]])
  expect(dialog.queryByRole('button', { name: '加载更早轨迹' })).toBeNull()
})

it('只读弹层在首屏数据到达前可关闭，Tab焦点循环、Esc和背景状态在关闭后返回来源', () => {
  const base = {
    open: true,
    detail: null as TaskDetailPayload | null,
    fallbackTask: task,
    loading: true,
    onClose: vi.fn(),
  }
  const layout = (open: boolean) => (
    <>
      <button className="origin">来源任务</button>
      <aside className="sidebar" />
      <div className="conversation-panel" />
      <TaskDetailLayer {...base} open={open} />
    </>
  )
  const view = render(layout(false))
  const origin = screen.getByRole('button', { name: '来源任务' })
  origin.focus()
  view.rerender(layout(true))
  const dlg = screen.getByRole('dialog')
  expect(within(dlg).getByText('任务详情加载中…')).toBeVisible()
  expect(within(dlg).getByRole('heading', { name: '核对票款' })).toBeVisible()
  expect(document.body.style.overflow).toBe('hidden')
  expect(document.querySelector('.sidebar')).toHaveAttribute('inert')
  const controls = within(dlg).getAllByRole('button')
  for (const control of controls)
    Object.defineProperty(control, 'offsetParent', { configurable: true, get: () => dlg })
  controls[0].focus()
  fireEvent.keyDown(controls[0], { key: 'Tab', shiftKey: true })
  expect(controls.at(-1)).toHaveFocus()
  fireEvent.keyDown(controls.at(-1)!, { key: 'Tab' })
  expect(controls[0]).toHaveFocus()
  view.rerender(layout(false))
  expect(origin).toHaveFocus()
  expect(document.querySelector('.sidebar')).not.toHaveAttribute('inert')
  expect(document.body.style.overflow).not.toBe('hidden')
})

it('窄屏任务详情从隐藏的右栏移到可见对话层并保留键盘焦点返回', () => {
  const base = {
    open: true,
    detail: null as TaskDetailPayload | null,
    fallbackTask: task,
    loading: false,
    mode: 'mobile',
    onClose: vi.fn(),
  }
  const layout = (open: boolean) => (
    <>
      <button className="origin">来源任务</button>
      <header className="topbar" />
      <div className="context" />
      <aside className="inspector" style={{ display: 'none' }}>
        <TaskDetailLayer {...base} open={open} />
      </aside>
    </>
  )
  try {
    const view = render(layout(false))
    const origin = screen.getByRole('button', { name: '来源任务' })
    origin.focus()
    view.rerender(layout(true))
    const dialog = screen.getByRole('dialog', { name: '任务详情' })
    expect(dialog.parentElement).toBe(document.body)
    expect(dialog).toHaveAttribute('data-task-id', task.id)
    expect(document.querySelector('.inspector')).toHaveAttribute('inert')
    expect(document.querySelector('.topbar')).toHaveAttribute('inert')
    expect(document.querySelector('.context')).toHaveAttribute('inert')
    view.rerender(layout(false))
    expect(origin).toHaveFocus()
    expect(document.querySelector('.inspector')).not.toHaveAttribute('inert')
    expect(document.querySelector('.topbar')).not.toHaveAttribute('inert')
    expect(document.querySelector('.context')).not.toHaveAttribute('inert')
  } finally { cleanup() }
})

it('任务行控制按真实状态及写权限显示；中断可以重试，已完成没有操作，提交期间禁用', async () => {
  const changes = vi.fn(async (_: TaskView, _action: 'retry' | 'cancel') => {})
  const props = { counts, filter: 'all' as const, loading: false, onFilterChange: vi.fn(), onOpenTask: vi.fn() }
  const statuses = ['pending', 'running', 'cancelled', 'failed', 'interrupted', 'done'] as const
  const tasks = statuses.map((status) => ({
    ...task,
    id: status,
    title: status,
    status,
    displayStatus:
      status === 'done' || status === 'running' || status === 'pending' ? status : ('failed' as const),
  }))
  const view = render(<TasksTab {...props} tasks={tasks} />)
  expect(screen.queryByRole('button', { name: /取消任务：|重试任务：/ })).toBeNull()
  view.rerender(<TasksTab {...props} tasks={tasks} onChangeTask={changes} />)
  expect(screen.getAllByRole('button', { name: /取消任务：/ })).toHaveLength(2)
  expect(screen.getAllByRole('button', { name: /重试任务：/ })).toHaveLength(3)
  expect(screen.queryByRole('button', { name: /任务：done/ })).toBeNull()
  const retry = screen.getByRole('button', { name: '重试任务：interrupted' })
  changes.mockRejectedValueOnce('unavailable')
  fireEvent.click(retry)
  expect(retry).toBeDisabled()
  expect(await screen.findByRole('alert')).toHaveTextContent('重试任务失败')
  expect(changes).toHaveBeenCalledWith(tasks[4], 'retry')
  expect(retry).not.toBeDisabled()
})

it('定位靠近列表末尾的任务时预留足够滚动距离，用户点击筛选后清除定位留白', () => {
  const props = {
    tasks: [task],
    counts,
    filter: 'all' as const,
    loading: false,
    onFilterChange: vi.fn(),
    onOpenTask: vi.fn(),
  }
  const host = document.createElement('div')
  host.id = 'insp-panel'
  document.body.appendChild(host)
  Object.defineProperty(host, 'clientHeight', { value: 800 })
  let top = 0
  Object.defineProperty(host, 'scrollTop', {
    get: () => top,
    set: (next: number) => {
      top = next
    },
  })
  const original = HTMLElement.prototype.getBoundingClientRect
  const rect = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (
    this: HTMLElement
  ) {
    if (this === host) return new DOMRect(0, 174, 280, 800)
    if (this.classList.contains('task-card')) return new DOMRect(0, 574 - top, 265, 120)
    if (this.classList.contains('task-jump-space')) return new DOMRect(0, 704 - top, 265, 0)
    return original.call(this)
  })
  try {
    render(<TasksTab {...props} jumpTaskId={task.id} />, { container: host })
    const spacer = host.querySelector<HTMLElement>('.task-jump-space')!
    expect(Number.parseFloat(spacer.style.height)).toBe(666)
    expect(host.querySelector('.task-card')!.getBoundingClientRect().top - 174).toBe(4)
    fireEvent.click(screen.getByRole('button', { name: /全部/ }))
    expect(spacer.style.height).toBe('')
    expect(top).toBe(0)
  } finally {
    rect.mockRestore()
    host.remove()
  }
})

it('同一会话的八种原始任务状态各显示唯一且准确的状态文案', () => {
  const entries = [
    ['pending', 'pending', '汇总预算', '未开始'],
    ['blocked', 'pending', '核对供应商', '已阻塞'],
    ['queued', 'pending', '整理报价', '排队中'],
    ['running', 'running', '验证账本', '进行中'],
    ['done', 'done', '归档凭证', '已完成'],
    ['failed', 'failed', '导入交易', '失败'],
    ['cancelled', 'failed', '更新计划', '已取消'],
    ['interrupted', 'failed', '比对合同', '已中断'],
  ] as const satisfies ReadonlyArray<readonly [string, TaskView['displayStatus'], string, string]>
  const tasks = entries.map(([status, displayStatus, title]): TaskView => ({
    id: `status-${status}`,
    sessionId: 'billing',
    title,
    mode: 'plan',
    status,
    displayStatus,
    createdAt: 1,
    updatedAt: 1,
  }))
  render(<TasksTab tasks={tasks} filter="all" loading={false} onFilterChange={vi.fn()} onOpenTask={vi.fn()} />)

  const list = screen.getByRole('list')
  expect(within(list).getAllByRole('listitem')).toHaveLength(entries.length)
  const labels = entries.map(([status, , title, label]) => {
    const card = within(list).getByRole('button', { name: (name) => name.startsWith(title) })
    const badge = within(card).getByText(label, { exact: true })
    expect(badge).toBeVisible()
    expect(badge).toHaveAttribute('data-status', status)
    return badge.textContent
  })
  expect(new Set(labels).size).toBe(entries.length)
})
