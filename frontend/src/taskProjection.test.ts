import { describe, expect, it } from 'vitest'
import {
  displayStatusOf,
  normalizeTaskDetail,
  normalizeTaskGraph,
  normalizeTaskView,
  normalizeTrace,
} from './taskData'
import {
  appendTrace,
  badgeLabel,
  badgeText,
  currentStepId,
  EVENT_CACHE_LIMIT,
  mergeTaskStep,
  mergeTaskStepView,
  mergeTaskView,
  TaskEventLog,
} from './taskEvents'

describe('任务事件顺序与投影', () => {
  it('重放、过期、轨迹空洞与旧协议缺失游标各自保留正确决策', () => {
    const log = new TaskEventLog()
    const accept = (id: number, step: number, name = 'task') =>
      log.accept({ type: 'task.step', id: name, eventId: id, stepId: 'verify', stepSeq: step })
    expect(accept(20, 1)).toEqual({ applied: true, duplicate: false, gap: false })
    expect(accept(21, 1)).toEqual({ applied: false, duplicate: true, gap: false })
    expect(accept(19, 2)).toEqual({ applied: false, duplicate: false, gap: false })
    expect(accept(20, 2).duplicate).toBe(true)
    expect(accept(22, 4).gap).toBe(true)
    expect(accept(23, 4, 'independent').gap).toBe(false)
    const trace = (seq: number) => log.accept({ type: 'task.trace', id: 'task', traceSeq: seq })
    expect(trace(1).applied).toBe(true)
    expect(trace(3).gap).toBe(true)
    expect(trace(3).applied).toBe(false)
    expect(log.cursor).toBe(23)
    for (let seq = 30; seq < 30 + EVENT_CACHE_LIMIT; seq++)
      log.accept({ type: 'task.updated', id: 'task', eventId: seq })
    expect(log.hasSeen(20)).toBe(false)
    expect(log.hasSeen(29 + EVENT_CACHE_LIMIT)).toBe(true)
    log.reset()
    expect(log.cursor).toBeNull()
    expect(trace(1).applied).toBe(true)
  })
  it.each([
    [undefined, 'pending'],
    ['queued', 'pending'],
    ['blocked', 'pending'],
    ['running', 'running'],
    ['failed', 'failed'],
    ['cancelled', 'failed'],
    ['interrupted', 'failed'],
    ['completed', 'done'],
    ['done', 'done'],
  ])('旧状态 %s 在四态筛选中落入 %s', (input, expected) => {
    expect(displayStatusOf(input)).toBe(expected)
  })
  it('未返回步骤和文件的旧快照也能打开，提供最新步骤、模式与显示状态', () => {
    const empty = normalizeTaskDetail(undefined, 's')
    expect(empty.task).toMatchObject({ title: '任务', sessionId: 's', mode: 'plan', displayStatus: 'pending' })
    expect([empty.steps, empty.traces, empty.deliverables]).toEqual([[], [], []])
    const running = normalizeTaskView({
      id: 't',
      sessionId: 's',
      title: '核账',
      mode: 'explore',
      createdAt: 1,
      updatedAt: 2,
      status: 'running',
    })
    const detail = normalizeTaskDetail({
      ...empty,
      task: running,
      steps: [{ id: 'one', seq: 1, title: '核验', status: 'pending', traceCount: 2 }],
      traces: [
        normalizeTrace({ id: 'x', category: 'observation', traceSeq: 1, tool: '读取', text: '结论', at: 9 }),
      ],
      tracesHasMore: true,
      currentStepId: 'one',
    })
    expect(detail.currentStepId).toBe('one')
    expect(detail.traces[0]).toMatchObject({ category: 'observe', seq: 1, text: '结论' })
    expect(detail.tracesHasMore).toBe(true)
    expect(currentStepId(detail.steps)).toBe('one')
    const step = mergeTaskStep(detail.steps[0], {
      id: 't',
      type: 'task.step',
      status: 'failed',
      traceCount: 3,
      failReason: '凭证缺页',
    })
    expect(step).toMatchObject({ status: 'failed', traceCount: 3, failReason: '凭证缺页' })
    expect(currentStepId([step])).toBeNull()
    expect(currentStepId([step, { id: 'two', status: 'running' }])).toBe('two')
    const updated = mergeTaskView(running, {
      id: 't',
      type: 'task.updated',
      title: '核账修订',
      status: 'done',
      displayStatus: 'done',
      progress: 100,
      updatedAt: 5,
    })
    expect(updated).toMatchObject({
      title: '核账修订',
      status: 'done',
      displayStatus: 'done',
      progress: 100,
      updatedAt: 5,
      sessionId: 's',
    })
    expect(running.status).toBe('running')
  })
  it('不同任务拥有独立轨迹，拓扑和徽标可处理空、边界与旧模式', () => {
    const a = normalizeTrace({ taskId: 'A', seq: 2, category: 'thought', text: '核账' })
    const b = normalizeTrace({ taskId: 'B', seq: 2, category: 'tool', stepId: 's', text: '查收' })
    const list = appendTrace([a], b)
    expect(a.category).toBe('think')
    expect(list).toHaveLength(2)
    expect(appendTrace(list, b)).toBe(list)
    expect(appendTrace(list, normalizeTrace({ taskId: 'B', seq: 1, category: 'other' }))[0].category).toBe(
      'action'
    )
    expect(normalizeTrace(null)).toMatchObject({ seq: 0, at: 0, text: '' })
    expect(normalizeTaskGraph(undefined)).toEqual({ nodes: [], edges: [], layers: [], total: 0 })
    const graph = normalizeTaskGraph({
      nodes: [
        {
          id: 'A',
          title: '核对',
          mode: 'explore',
          status: 'running',
          displayStatus: 'running',
          dependsOn: [],
          progress: 20,
        },
      ],
      edges: [],
      layers: [{ index: 0, nodeIds: ['A'] }],
    })
    expect(graph.nodes[0]).toMatchObject({ id: 'A', dependsOn: [], progress: 20, mode: 'explore' })
    expect(graph.total).toBe(1)
    expect([NaN, -1, 0, 1, 9, 10, 40].map(badgeText)).toEqual([null, null, null, '1', '9', '9+', '9+'])
    expect([0, 1, 10].map(badgeLabel)).toEqual(['任务，0 个进行中', '任务，1 个进行中', '任务，9 个以上进行中'])
  })
})

it('迟到任务帧不覆盖持久进度，旧服务无时标仍区分终态与新尝试', () => {
  const confirmed = normalizeTaskView({ id: 'verify', sessionId: 'owner', status: 'running', progress: 40, updatedAt: 400, attempt: 2 })
  const update = (fields: Record<string, unknown>) => ({ type: 'task.updated' as const, id: 'verify', ...fields })
  expect(mergeTaskView(confirmed, update({ progress: 30, updatedAtMs: 350, attempt: 2 }))).toBe(confirmed)
  expect(mergeTaskView(confirmed, update({ progress: 25, attempt: 2 }))).toBe(confirmed)
  expect(mergeTaskView(confirmed, update({ progress: 99, updatedAtMs: 500, attempt: 1 }))).toBe(confirmed)
  const done = mergeTaskView(confirmed, update({ progress: 100, status: 'done', updatedAtMs: 500, attempt: 2 }))
  expect(mergeTaskView(done, update({ progress: 100, status: 'running', attempt: 2 }))).toBe(done)
  expect(mergeTaskView(done, update({ progress: 0, status: 'queued', updatedAtMs: 600, attempt: 3 }))).toMatchObject({ progress: 0, status: 'queued', attempt: 3, updatedAt: 600 })
})

it('步骤事件实时投影到列表卡并忽略旧执行代次，完整终态步骤可替换而缺省steps不清空', () => {
  const task = normalizeTaskView({
    id: 'scheduled', sessionId: 'owner', status: 'running', progress: 90, updatedAt: 400, attempt: 2,
    steps: [
      { id: 'one', title: '收集', status: 'done' },
      { id: 'two', title: '核验', status: 'pending' },
      { id: 'three', title: '交付', status: 'pending' },
    ],
  })
  const doneStep = mergeTaskStepView(task, {
    type: 'task.step', id: task.id, attempt: 2, stepId: 'two', seq: 2, status: 'done',
  })
  expect(doneStep.steps?.map((step) => step.status)).toEqual(['done', 'done', 'pending'])
  expect(mergeTaskStepView(doneStep, {
    type: 'task.step', id: task.id, attempt: 1, stepId: 'three', seq: 3, status: 'done',
  })).toBe(doneStep)

  const terminal = mergeTaskView(doneStep, {
    type: 'task.updated', id: task.id, status: 'done', progress: 100, attempt: 2,
    updatedAtMs: 500,
    steps: task.steps?.map((step) => ({ ...step, status: 'done' })),
  })
  expect(terminal.steps?.map((step) => step.status)).toEqual(['done', 'done', 'done'])
  const partial = mergeTaskView(terminal, { type: 'task.updated', id: task.id, status: 'done', attempt: 2 })
  expect(partial.steps).toEqual(terminal.steps)
})
