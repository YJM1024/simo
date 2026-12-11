import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
const metricMock = vi.hoisted(() => ({ getMetrics: vi.fn(), request: vi.fn() }))
vi.mock('../api', () => metricMock)
import { MetricsDashboard, type MetricsDashboardData } from './library'

it('指标缺测和部分采样有明确标注，明细保留公开字段并跳过内部标识', async () => {
  const data: MetricsDashboardData = {
    range: '7d', timezone: 'Asia/Shanghai', from: 1_760_000_000_000, to: 1_760_001_000_000, partialToday: true,
    totals: {
      ttftP50Ms: null, ttftP90Ms: null, durationP50Ms: 125, durationP90Ms: 250, turns: 5, messages: 6,
      tasks: 7, failures: 1, promptTokens: 200, completionTokens: 100, reasoningTokens: 25, totalTokens: 300,
    },
    series: [{ date: '2025-10-09', messages: 0, turns: 0, tasks: 0, totalTokens: 0, failures: 0 }],
    availability: { replySpeed: 'ready', ttft: 'missing', taskCompletion: 'partial', taskReopen: 'missing', sessions: 'partial' },
    kpis: {
      topics: { newSessions: 1, activeSessions: 2 }, sessions: { total: 3, active: 2, archived: 1 },
      reply: { p50: 125, p90: 250, sample: 3 },
    },
    taskQuality: {
      completionRate: { value: 0.75, numerator: 3, denominator: 4 }, firstPassRate: { value: null, numerator: 0, denominator: 0 },
      reworkRate: { value: null, numerator: 0, denominator: 0 }, response: { p50: 120, p90: 280, sample: 3 },
    },
    tables: {
      tokensBySession: [{ sessionId: 'private-scope', title: '核对回执', count: 300, internal: true, terminal: false, extra: { note: 'private-detail' } }],
      latencySamples: [],
    },
  }
  const switchWindow = vi.fn()
  metricMock.getMetrics.mockResolvedValue({ ...data, range: '30d' })
  const { rerender } = render(<MetricsDashboard state="partial" data={data} onWindowChange={switchWindow} />)
  expect(screen.getByText(/今日未完整/)).toBeVisible()
  expect(screen.getByText('待埋点：首字延迟、任务重开')).toBeVisible()
  expect(screen.getByText('部分数据：任务完成、会话')).toBeVisible()
  expect(screen.getByText('125ms / 250ms')).toBeVisible()
  expect(screen.getByText('完成率 75.0% (3/4)')).toHaveTextContent('部分数据')
  expect(screen.getByText('一次完成 无数据')).toBeVisible()
  expect(screen.getByText('任务响应 p50 120ms / p90 280ms')).toHaveTextContent('样本不足')
  fireEvent.click(screen.getByRole('button', { name: '30天' }))
  expect(switchWindow).toHaveBeenCalledExactlyOnceWith('30d')

  const compareButton = screen.getByRole('button', { name: '对比周期' })
  fireEvent.click(compareButton)
  await waitFor(() => expect(metricMock.getMetrics).toHaveBeenCalledExactlyOnceWith('30d'))
  expect(await screen.findByText('窗口对比')).toBeVisible()
  fireEvent.change(screen.getByLabelText('告警指标'), { target: { value: 'replyP90' } })
  const alertThreshold = screen.getByLabelText('告警阈值')
  expect(alertThreshold).toBeVisible()
  fireEvent.change(alertThreshold, { target: { value: '1' } })
  expect(screen.getByRole('alert')).toHaveTextContent('回复耗时 p90达到告警阈值')
  expect(localStorage.getItem('simo.metrics.failureAlert')).toBe('1')
  expect(localStorage.getItem('simo.metrics.alertMetric')).toBe('replyP90')
  expect(screen.getByRole('table', { name: '指标窗口对比' })).toBeVisible()
  expect(screen.getByRole('button', { name: '导出 CSV' })).toBeEnabled()

  const sessionDetail = screen.getByText('Token 按会话').closest('details')!
  fireEvent.click(within(sessionDetail).getByText('Token 按会话'))
  const table = within(within(sessionDetail).getByRole('table'))
  expect(table.getByRole('cell', { name: '核对回执' })).toBeVisible()
  expect(table.getByRole('cell', { name: '300' })).toBeVisible()
  expect(table.getByRole('cell', { name: '—' })).toBeVisible()
  expect(table.queryByRole('columnheader', { name: /sessionId|internal|terminal/ })).toBeNull()
  expect(sessionDetail).not.toHaveTextContent(/private-scope|private-detail/)
  const latency = screen.getByText('延迟分位').closest('details')!
  fireEvent.click(within(latency).getByText('延迟分位'))
  expect(within(latency).getByText('暂无数据')).toBeVisible()
  expect(within(latency).queryByRole('table')).toBeNull()

  const retry = vi.fn()
  rerender(<MetricsDashboard state="error" data={data} errorMessage="当前账号没有查看指标的权限。" onRetry={retry} />)
  expect(screen.getByText('指标暂不可用')).toBeVisible()
  expect(screen.getByText('当前账号没有查看指标的权限。')).toBeVisible()
  expect(screen.getByRole('button', { name: '重试' })).toBeEnabled()
  expect(screen.getByRole('button', { name: '导出 CSV' })).toBeDisabled()
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  expect(retry).toHaveBeenCalledOnce()
})
