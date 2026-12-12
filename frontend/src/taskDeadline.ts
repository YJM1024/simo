import type { TaskEvent, TaskView } from './types'

interface DeadlineReminder { sessionId: string; deadlineAt: number; at: number }
export type TaskDeadlineReminders = Record<string, DeadlineReminder>

export function recordTaskDeadlineReminder(current: TaskDeadlineReminders, event: TaskEvent, sessionId: string): TaskDeadlineReminders {
  const { deadlineAt, at } = event
  if (!sessionId || event.sessionId !== sessionId || !event.id || typeof deadlineAt !== 'number' ||
      !Number.isSafeInteger(deadlineAt) || deadlineAt <= 0 || typeof at !== 'number' || !Number.isSafeInteger(at) || at < deadlineAt) return current
  const previous = current[event.id]
  if (previous?.sessionId === sessionId && previous.deadlineAt >= deadlineAt) return current
  return { ...current, [event.id]: { sessionId, deadlineAt, at } }
}

export function taskWithDeadlineReminder(task: TaskView | null, reminders: TaskDeadlineReminders): TaskView | null {
  if (!task || task.deadlineRemindedAt) return task
  const hint = reminders[task.id]
  if (!hint || hint.sessionId !== task.sessionId || hint.deadlineAt !== task.deadlineAt) return task
  return { ...task, deadlineRemindedAt: hint.at }
}

export function taskOverdueMinutes(task: TaskView | undefined, now = Date.now()): number | null {
  if (!task?.deadlineAt || !task.deadlineRemindedAt || task.deadlineRemindedAt < task.deadlineAt ||
      ['done', 'failed', 'cancelled', 'interrupted'].includes(task.status)) return null
  return Math.max(1, Math.ceil((Math.max(now, task.deadlineRemindedAt) - task.deadlineAt) / 60_000))
}
