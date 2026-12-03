import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ScheduleDashboard } from './ScheduleDashboard'

const schedule = { id:'sc-1', sessionId:'main', title:'晨间回顾', trigger:{type:'daily',expr:'09:00',timezone:'Asia/Shanghai'}, prompt:'整理昨天进展', enabled:true, nextRunAt:1800000000000, lastRunAt:0, lastStatus:'', runCount:0 }
beforeEach(() => { vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
  const method=init?.method ?? 'GET'
  if (url === '/api/schedules' && method === 'GET') return new Response(JSON.stringify({ schedules:[schedule] }),{status:200})
  if (url === '/api/schedules' && method === 'POST') return new Response(JSON.stringify({schedule}),{status:201})
  return new Response(JSON.stringify({ok:true}),{status:200})
})) })
afterEach(() => { cleanup(); vi.unstubAllGlobals() })

it('loads the schedule list and exposes timezone, next run and status', async () => {
  render(<ScheduleDashboard sessionId="main" />)
  expect(await screen.findByText('晨间回顾')).toBeTruthy()
  expect(screen.getByText(/Asia\/Shanghai/)).toBeTruthy()
  expect(screen.getAllByText(/下次运行/).length).toBeGreaterThan(1)
})
it('creates a schedule and refreshes the list', async () => {
  render(<ScheduleDashboard sessionId="main" />)
  fireEvent.change(await screen.findByLabelText('名称'),{target:{value:'每晚总结'}})
  fireEvent.change(screen.getByLabelText('执行内容'),{target:{value:'总结今日'}})
  fireEvent.click(screen.getByRole('button',{name:'创建任务'}))
  await waitFor(() => expect(screen.getByRole('status').textContent).toContain('已创建'))
  expect(fetch).toHaveBeenCalledWith('/api/schedules', expect.objectContaining({method:'POST'}))
})
it('surfaces API failure with a retry action', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => new Response('{}',{status:500})))
  render(<ScheduleDashboard sessionId="main" />)
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.getByRole('button',{name:'重试'})).toBeTruthy()
})
it('shows an execution failure notification and offers an explicit retry', async () => {
  const failed = { ...schedule, lastStatus:'failed', runCount:2 }
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    if (url === '/api/schedules' && !init?.method) return new Response(JSON.stringify({schedules:[failed]}),{status:200})
    return new Response(JSON.stringify({ok:true}),{status:200})
  }))
  render(<ScheduleDashboard sessionId="main" />)
  expect(await screen.findByRole('alert')).toHaveTextContent('最近一次执行失败')
  fireEvent.click(screen.getByRole('button',{name:'重试'}))
  await waitFor(() => expect(fetch).toHaveBeenCalledWith('/api/schedules/sc-1/run-now',expect.objectContaining({method:'POST'})))
})
it('opens the linked durable session notification for a failed schedule', async () => {
  const failed = { ...schedule, lastStatus:'failed', sessionId:'session-receipt' }
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({schedules:[failed]}),{status:200})))
  const openSession=vi.fn()
  render(<ScheduleDashboard sessionId="main" onOpenSession={openSession} />)
  fireEvent.click(await screen.findByRole('button',{name:'查看执行通知'}))
  expect(openSession).toHaveBeenCalledExactlyOnceWith('session-receipt')
})

it('localizes schedule actions, empty and retry states while preserving user supplied title and prompt', async () => {
  window.localStorage.setItem('simo.preferences', JSON.stringify({ theme: 'light', language: 'en-US' }))
  render(<ScheduleDashboard sessionId="main" />)
  expect(await screen.findByRole('heading', { name: 'Schedules' })).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Create scheduled task' })).toBeTruthy()
  expect(screen.getByLabelText('Name')).toBeTruthy()
  expect(screen.getByLabelText('Instructions')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Run now' })).toBeTruthy()
  expect(screen.getByText('晨间回顾')).toBeTruthy()
  expect(screen.getByText('整理昨天进展')).toBeTruthy()
})
