import { expect, it } from 'vitest'
import { recordTaskDeadlineReminder, taskOverdueMinutes, taskWithDeadlineReminder } from './taskDeadline'
import type { TaskEvent, TaskView } from './types'

const task: TaskView = {
  id: 'receipt', sessionId: 'owner', title: '核对凭证', mode: 'plan', displayStatus: 'running',
  status: 'running', progress: 30, createdAt: 1, updatedAt: 10, deadlineAt: 100,
}
const reminder: TaskEvent = { type: 'task.reminder', id: task.id, sessionId: task.sessionId, deadlineAt: 100, at: 101 }

it('只记属于当前会话、已确实到期的任务提醒，并拒绝重放和旧时限', () => {
  const empty = {}
  for (const event of [{ ...reminder, sessionId: 'other' }, { ...reminder, sessionId: undefined },
    { ...reminder, at: 99 }, { ...reminder, deadlineAt: '100' }, { ...reminder, deadlineAt: 0 }]) {
    expect(recordTaskDeadlineReminder(empty, event, task.sessionId)).toBe(empty)
  }
  const record = recordTaskDeadlineReminder(empty, reminder, task.sessionId)
  expect(recordTaskDeadlineReminder(record, { ...reminder, at: 102 }, task.sessionId)).toBe(record)
  expect(taskWithDeadlineReminder({ ...task, deadlineAt: 200 }, record)?.deadlineRemindedAt).toBeUndefined()
  expect(taskWithDeadlineReminder({ ...task, sessionId: 'other' }, record)?.deadlineRemindedAt).toBeUndefined()
  expect(taskWithDeadlineReminder(null, record)).toBeNull()
  expect(taskWithDeadlineReminder(task, record)).toEqual({ ...task, deadlineRemindedAt: 101 })
})

it('以服务端已确认提醒计算显示分钟，终态或尚无提醒不显示', () => {
  const reminded = { ...task, deadlineRemindedAt: 101 }
  expect(taskOverdueMinutes(task, 200)).toBeNull()
  expect(taskOverdueMinutes(reminded, 95)).toBe(1)
  expect(taskOverdueMinutes(reminded, 60_101)).toBe(2)
  expect(taskOverdueMinutes({ ...reminded, status: 'done' }, 200)).toBeNull()
  expect(taskOverdueMinutes({ ...reminded, deadlineAt: 200 }, 205)).toBeNull()
})
