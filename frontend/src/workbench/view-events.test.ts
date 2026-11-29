import { afterEach, expect, it, vi } from 'vitest'
import { publishViewChange, watchViewBindings, watchViewList } from './view-events'

afterEach(() => vi.useRealTimers())
it('订阅当前会话，结构变化只刷新对应页，重连后重新读取', () => {
  const list = vi.fn(),
    detail = vi.fn(),
    offList = watchViewList('A', list),
    off = watchViewBindings('A', 'view-1', [], detail)
  try {
    publishViewChange('B', 'view.updated', 'view-1')
    publishViewChange('A', 'view.render', 'view-1')
    expect(list).not.toHaveBeenCalled()
    expect(detail).not.toHaveBeenCalled()
    publishViewChange('A', 'view.updated', 'view-2')
    expect(list).toHaveBeenCalledTimes(1)
    expect(detail).not.toHaveBeenCalled()
    publishViewChange('A', 'view.updated', 'view-1')
    publishViewChange('A', 'reconnected')
    expect(list).toHaveBeenCalledTimes(3)
    expect(detail).toHaveBeenCalledTimes(2)
  } finally {
    offList()
    off()
  }
  publishViewChange('A', 'view.updated', 'view-1')
  expect(detail).toHaveBeenCalledTimes(2)
})

it('只响应该块声明的事件，短时间的任务进度合并一次，卸载取消待刷', () => {
  vi.useFakeTimers()
  const refresh = vi.fn()
  const off = watchViewBindings(
    'A',
    'v',
    [
      {
        id: 'p',
        type: 'progress',
        data: { action: 'task.get', refresh: { on: ['ws:task.updated'], maxEverySec: 3 } },
      },
    ],
    refresh
  )
  publishViewChange('A', 'message.created')
  publishViewChange('B', 'task.updated')
  vi.advanceTimersByTime(1000)
  expect(refresh).not.toHaveBeenCalled()
  publishViewChange('A', 'task.progress')
  publishViewChange('A', 'task.updated')
  vi.advanceTimersByTime(1999)
  expect(refresh).not.toHaveBeenCalled()
  vi.advanceTimersByTime(1)
  expect(refresh).toHaveBeenCalledOnce()
  publishViewChange('A', 'task.updated')
  off()
  vi.runAllTimers()
  expect(refresh).toHaveBeenCalledOnce()
})
