import { fireEvent, screen, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, expect, it } from 'vitest'
import { at, createSnapshot } from './App.test-utils'
import { installAppIntegration, launch } from './App.integration.test-utils'
import type { TaskView } from './types'

const { server, useSnapshot } = installAppIntegration()
let snapshot: ReturnType<typeof createSnapshot>
let tasks: TaskView[]

beforeEach(() => {
  snapshot = createSnapshot()
  tasks = []
  useSnapshot(snapshot, () => tasks)
})

it('工作台指标区分无样本、部分和缺失的统计，切换时间窗可查每日及按模型明细', async () => {
  const windows: Array<{range:string|null; timezone:string|null}> = []
  const totals = {ttftP50Ms: 30, ttftP90Ms: 150, durationP50Ms: 140, durationP90Ms: 280,
    turns:6, messages:12, tasks:4, failures:1, promptTokens:800, completionTokens:350, reasoningTokens:40, totalTokens:1190}
  let reject = true
  server.use(
    http.get('/api/metrics', ({request}) => {
      const query = new URL(request.url).searchParams
      const range = query.get('range')
      windows.push({range, timezone: query.get('tz')})
      if (reject) { reject = false; return HttpResponse.json({error:'unavailable'}, {status: 502}) }
      return HttpResponse.json({
        range, timezone:'Asia/Shanghai', from:at - 9000, to:at, totals, partialToday:true,
        availability:range === '7d' ? {replySpeed:'missing', ttft:'partial', taskAttempts:'partial', sessions:'partial'} : {},
        kpis:{reply:{sample:28, p50:140, p90:280}, ttft:{sample:20, p50:30, p90:150}, sessions:{total:8, active:5, archived:3}},
        taskQuality:{completionRate:{value:0.75,numerator:3,denominator:4}, firstPassRate:{value:null,numerator:0,denominator:0},
          reworkRate:{value:0.25,numerator:1,denominator:4}, response:{p50:130,p90:null,sample:11}},
        series:[{...totals,date:'2026-11-29'}],
        tables:{tokensByModel:[{model:'mock-audit', total:1190, sessionId:'private-scope'}], tokensBySession:[]},
      })
    }),
    http.get('/api/views', () => HttpResponse.json({views:[]})),
  )
  await launch()
  fireEvent.click(within(screen.getByRole('navigation',{name:'页面'})).getByRole('button',{name:'工作台'}))
  const dashboard = within(await screen.findByRole('region',{name:'指标仪表盘'}))
  expect(await dashboard.findByText('指标暂不可用')).toBeVisible()
  expect(dashboard.getByText('指标服务暂不可用，请稍后重试。')).toBeVisible()
  fireEvent.click(dashboard.getByRole('button',{name:'重试'}))
  expect(await dashboard.findByText('待埋点：回复耗时')).toBeVisible()
  expect(dashboard.getByText(/部分数据：首字延迟/)).toBeVisible()
  expect(dashboard.getByText(/今日未完整/)).toBeVisible()
  expect(dashboard.getByText(/完成率 75.0%/)).toBeVisible()
  expect(dashboard.getByText(/一次完成 无数据/)).toBeVisible()
  fireEvent.click(dashboard.getByRole('button',{name:'30天'}))
  expect(await dashboard.findByText('140ms / 280ms')).toBeVisible()
  expect(dashboard.getByText('30ms / 150ms')).toBeVisible()
  expect(dashboard.queryByText('待埋点：回复耗时')).toBeNull()
  const byModel = dashboard.getByText(/Token 按模型/).closest('details')!
  fireEvent.click(byModel.querySelector('summary')!)
  expect(within(byModel).getByRole('cell',{name:'mock-audit'})).toBeVisible()
  expect(within(byModel).queryByText('private-scope')).toBeNull()
  expect(windows.map(item=>item.range)).toEqual(['7d','7d','30d'])
  expect(windows.every(item=>Boolean(item.timezone))).toBe(true)
})
