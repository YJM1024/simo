import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { MetricsDashboard, type MetricsDashboardData } from './library'

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

it('工作台只在指标可用时导出当前周期 CSV，保留真实零值和未采样字段的区别', async () => {
  const data: MetricsDashboardData = {
    range: '7d', timezone: 'Asia/Shanghai', from: 0, to: 1,
    totals: { messages: 5, turns: 2, tasks: 0, failures: 1, totalTokens: 20,
      promptTokens: 12, completionTokens: 8, reasoningTokens: 0, ttftP50Ms: null, ttftP90Ms: null, durationP50Ms: null, durationP90Ms: null },
    series: [
      { date: '2026-12-11', messages: 0, turns: 0, tasks: 0, failures: 0, totalTokens: 0 },
      { date: '2026-12-12', messages: 5, turns: 2, failures: 1, totalTokens: 20 },
    ],
  }
  const create = vi.fn((_blob: Blob) => 'blob:dashboard/export')
  const revoke = vi.fn()
  vi.stubGlobal('URL', class extends URL { static createObjectURL = create; static revokeObjectURL = revoke })
  const downloads: Array<[string, string]> = []
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
    downloads.push([this.href, this.download])
  })
  vi.useFakeTimers()
  const view = render(<MetricsDashboard data={data} state="error" />)
  expect(screen.getByRole('button', { name: '导出 CSV' })).toBeDisabled()
  view.rerender(<MetricsDashboard data={data} state="ready" />)
  fireEvent.click(screen.getByRole('button', { name: '导出 CSV' }))
  expect(downloads).toEqual([['blob:dashboard/export', 'simo-metrics-7d-Asia-Shanghai.csv']])
  expect(create).toHaveBeenCalledTimes(1)
  const blob = create.mock.calls[0][0]
  expect(blob.type).toBe('text/csv;charset=utf-8')
  act(() => vi.advanceTimersByTime(1000))
  expect(revoke).toHaveBeenCalledExactlyOnceWith('blob:dashboard/export')
  vi.useRealTimers()
  const bytes = await new Promise<ArrayBuffer>((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(reader.result as ArrayBuffer)
    reader.onerror = () => reject(reader.error)
    reader.readAsArrayBuffer(blob)
  })
  expect(Array.from(new Uint8Array(bytes).slice(0, 3))).toEqual([0xef, 0xbb, 0xbf])
  expect(new TextDecoder().decode(bytes).split('\r\n')).toEqual([
    'date,messages,turns,tasks,failures,totalTokens',
    '"2026-12-11",0,0,0,0,0',
    '"2026-12-12",5,2,"",1,20',
  ])
})
