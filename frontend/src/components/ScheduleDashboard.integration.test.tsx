import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { ScheduleDashboard } from './ScheduleDashboard'

afterEach(() => { cleanup(); vi.unstubAllGlobals(); vi.restoreAllMocks() })

it('persists a complete schedule edit, supports each recurring rule and confirms destructive removal', async () => {
  let current: Record<string, any> | null = {
    id: 'integration-schedule', sessionId: 'main', title: 'Morning review',
    trigger: { type: 'daily', expr: '09:00', timezone: 'Asia/Shanghai' },
    prompt: 'Summarize yesterday', enabled: true, nextRunAt: 1800000000000,
    lastRunAt: 0, lastStatus: '', runCount: 0,
  }
  const calls: Array<{ url: string; method: string; body?: any }> = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    const method = init?.method ?? 'GET'
    const body = init?.body ? JSON.parse(String(init.body)) : undefined
    calls.push({ url, method, body })
    if (url === '/api/schedules' && method === 'GET') return Response.json({ schedules: current ? [current] : [] })
    if (url === '/api/schedules/integration-schedule' && method === 'PATCH') {
      if ('enabled' in body) current = { ...current!, enabled: body.enabled }
      else current = { ...current!, title: body.title, prompt: body.prompt, trigger: body.trigger }
      return Response.json({ schedule: current })
    }
    if (url === '/api/schedules/integration-schedule/run-now' && method === 'POST') return Response.json({ ok: true })
    if (url === '/api/schedules/integration-schedule' && method === 'DELETE') { current = null; return Response.json({ ok: true }) }
    return Response.json({ error: 'unexpected request' }, { status: 404 })
  }))
  const confirm = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true)
  render(<ScheduleDashboard sessionId="main" />)
  await screen.findByText('Morning review')

  fireEvent.change(screen.getByLabelText('重复规则'), { target: { value: 'weekly' } })
  expect(screen.getByLabelText('规则值')).toHaveValue('1 09:00')
  fireEvent.change(screen.getByLabelText('重复规则'), { target: { value: 'cron' } })
  expect(screen.getByLabelText('规则值')).toHaveValue('0 9 * * *')
  fireEvent.change(screen.getByLabelText('重复规则'), { target: { value: 'interval' } })
  expect(screen.getByLabelText('规则值')).toHaveValue('3600')
  fireEvent.change(screen.getByLabelText('重复规则'), { target: { value: 'once' } })

  fireEvent.click(screen.getByRole('button', { name: '编辑' }))
  const edit = document.querySelector('.schedule-edit') as HTMLElement
  fireEvent.change(within(edit).getByLabelText('名称'), { target: { value: 'Morning review v2' } })
  fireEvent.change(within(edit).getByLabelText('执行内容'), { target: { value: 'Summarize and label follow-ups' } })
  fireEvent.change(within(edit).getByLabelText('时区'), { target: { value: 'Europe/London' } })
  fireEvent.change(within(edit).getByLabelText('规则值'), { target: { value: '10:30' } })
  fireEvent.click(within(edit).getByRole('button', { name: '保存修改' }))
  expect(await screen.findByText('定时任务已更新')).toBeVisible()
  expect(calls.find(call => call.method === 'PATCH')?.body.trigger).toEqual({ type: 'daily', expr: '10:30', timezone: 'Europe/London' })

  fireEvent.click(screen.getByRole('button', { name: '编辑' }))
  const cancelledEdit = document.querySelector('.schedule-edit') as HTMLElement
  fireEvent.change(within(cancelledEdit).getByLabelText('名称'), { target: { value: 'unsaved draft' } })
  fireEvent.click(within(cancelledEdit).getByRole('button', { name: '取消' }))
  expect(screen.getByText('Morning review v2')).toBeVisible()
  expect(calls.filter(call => call.method === 'PATCH')).toHaveLength(1)

  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  await waitFor(() => expect(calls.filter(call => call.url === '/api/schedules' && call.method === 'GET').length).toBeGreaterThan(1))

  fireEvent.click(screen.getByRole('button', { name: '暂停' }))
  await screen.findByText('已暂停')
  fireEvent.click(screen.getByRole('button', { name: '立即运行' }))
  await screen.findByText('已触发运行；执行结果会显示在最近状态中')
  fireEvent.click(screen.getByRole('button', { name: '删除' }))
  expect(confirm).toHaveBeenCalledTimes(1)
  expect(calls.some(call => call.method === 'DELETE')).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: '删除' }))
  await screen.findByText('定时任务已删除')
  await waitFor(() => expect(calls.map(call => `${call.method} ${call.url}`)).toEqual(expect.arrayContaining([
    'PATCH /api/schedules/integration-schedule',
    'POST /api/schedules/integration-schedule/run-now',
    'DELETE /api/schedules/integration-schedule',
  ])))
})
