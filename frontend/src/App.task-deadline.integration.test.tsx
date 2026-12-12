import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { expect, it } from 'vitest'
import { createSnapshot } from './App.test-utils'
import { frame, installAppIntegration, launch, task } from './App.integration.test-utils'

const { server, useSnapshot } = installAppIntegration()

it('当前任务收到到期提醒后详情显示且无需重新读取，相同提醒只显示一次，刷新从持久详情恢复', async () => {
  const snapshot = createSnapshot()
  const running = task({ id: 'deadline-report', title: '准备凭证摘要', deadlineAt: Date.now() - 1000 })
  const notice = { taskId: running.id, sessionId: 'main', deadlineAt: running.deadlineAt, at: Date.now() }
  snapshot.messages.main.push({ id: 'deadline-message', role: 'agent', category: 'task', sessionId: 'main',
    at: notice.at, status: 'done', text: '正在准备凭证摘要', taskId: running.id })
  useSnapshot(snapshot, () => [running])
  let details = 0
  let taskLists = 0
  let storedAt: number | undefined
  server.use(
    http.get('/api/sessions/main/tasks', () => {
      taskLists++
      return HttpResponse.json({ tasks: [running], counts: { all: 1, running: 1 } })
    }),
    http.get('/api/sessions/main/tasks/' + running.id, () => {
      details++
      return HttpResponse.json({ task: { ...running, deadlineRemindedAt: storedAt }, traces: [], steps: [] })
    }),
  )
  const mounted = await launch()
  await waitFor(() => expect(taskLists).toBeGreaterThan(0))
  const openDetail = async () => {
    fireEvent.click(await screen.findByRole('button', { name: '查看任务：准备凭证摘要' }))
    const detail = await screen.findByRole('dialog', { name: '任务详情' })
    await waitFor(() => expect(within(detail).queryByText('任务详情加载中…')).toBeNull())
    return detail
  }
  const detail = await openDetail()
  const liveStatus = () => detail.querySelector('[data-task-deadline-reminder="deadline-report"]')
  const statusPill = detail.querySelector('.task-status')
  const controls = within(detail).getAllByRole('button').length
  const baseline = { taskLists, details }
  frame('task.reminder', { ...notice, sessionId: 'child' }, 50)
  expect(liveStatus()).toBeNull()
  frame('task.reminder', notice, 54)
  expect(liveStatus()).toHaveTextContent('已超出预计 1 分钟')
  expect(liveStatus()).toHaveAttribute('role', 'status')
  frame('task.reminder', notice, 54)
  frame('task.reminder', notice, 55)
  await new Promise(resolve => setTimeout(resolve, 400)) // Allow the existing task refresh debounce to elapse.
  expect({ taskLists, details }).toEqual(baseline)
  expect(detail.querySelectorAll('[data-task-deadline-reminder]')).toHaveLength(1)
  expect(detail.querySelector('.task-status')).toBe(statusPill)
  expect(statusPill).toHaveAttribute('data-status', 'running')
  expect(within(detail).getAllByRole('button')).toHaveLength(controls)

  storedAt = notice.at
  mounted.unmount()
  await launch()
  const reloaded = await openDetail()
  expect(within(reloaded).getByText('已超出预计 1 分钟')).toBeVisible()
  expect(reloaded.querySelectorAll('[data-task-deadline-reminder]')).toHaveLength(1)
})
