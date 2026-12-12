import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { Message } from '../types'
import { nearestTickIndex, Timeline, TimelineGroups, TimelineTip, type TimelineGroupMessage } from './library'

const msg = (id: string, sessionId: string, at: number): TimelineGroupMessage => ({
  id,
  sessionId,
  sessionTitle: sessionId === 'root' ? '总账' : '财务',
  sessionOrder: sessionId === 'root' ? 0 : 1,
  isCurrentSession: sessionId !== 'root',
  role: id === 'a' ? 'user' : 'agent',
  at,
  dateKey: '2026-01-01',
  summary: '摘要' + id,
  category: 'progress',
})
const rect = (x: number, y: number, height = 8) => ({
  x,
  y,
  top: y,
  left: x,
  right: x + 8,
  bottom: y + height,
  width: 8,
  height,
  toJSON: () => ({}),
})
afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.useRealTimers()
})

it('祖先与当前消息分组，点空白处命中最近刻度，端点及两个中心的正中点确定', () => {
  const onJump = vi.fn()
  render(
    <TimelineGroups
      messages={[msg('b', 'child', 2), msg('c', 'child', 3), msg('a', 'root', 1)]}
      currentSessionId="child"
      activeMessageId="b"
      onJump={onJump}
    />
  )
  const rail = screen.getByRole('navigation')
  const bars = within(rail).getAllByRole('button')
  expect(bars).toHaveLength(3)
  expect(bars[0].parentElement).toHaveAttribute('aria-label', '上级会话：总账')
  expect(bars[1].parentElement).toHaveAttribute('aria-label', '当前会话：财务')
  expect(bars[1]).toHaveAttribute('aria-current', 'true')
  bars.forEach((bar, i) => vi.spyOn(bar, 'getBoundingClientRect').mockReturnValue(rect(20, 10 + i * 10)))
  for (const y of [-10, 19, 20, 999]) fireEvent.click(rail, { clientY: y })
  expect(onJump.mock.calls).toEqual([['a'], ['a'], ['b'], ['c']])
  expect(nearestTickIndex([null], 6)).toBe(-1)
  fireEvent.click(bars[2])
  expect(onJump).toHaveBeenLastCalledWith('c')
})

it('在刻度间用键盘移动，焦点打开摘要，Escape关闭，移出只在宽限后关闭', () => {
  vi.useFakeTimers()
  render(
    <TimelineGroups
      messages={[msg('a', 'root', 1), msg('b', 'child', 2), msg('c', 'child', 3)]}
      currentSessionId="child"
      onJump={vi.fn()}
    />
  )
  const bars = within(screen.getByRole('navigation')).getAllByRole('button')
  act(() => bars[0].focus())
  expect(screen.getByRole('tooltip')).toHaveTextContent('摘要a')
  fireEvent.keyDown(bars[0], { key: 'End' })
  expect(bars[2]).toHaveFocus()
  fireEvent.keyDown(bars[2], { key: 'ArrowUp' })
  expect(bars[1]).toHaveFocus()
  expect(screen.getByRole('tooltip')).toHaveTextContent('进度汇报')
  fireEvent.keyDown(bars[1], { key: 'Home' })
  expect(bars[0]).toHaveFocus()
  fireEvent.keyDown(bars[0], { key: 'ArrowDown' })
  expect(bars[1]).toHaveFocus()
  fireEvent.keyDown(bars[1], { key: 'Escape' })
  expect(screen.queryByRole('tooltip')).toBeNull()
  act(() => bars[2].focus())
  fireEvent.mouseLeave(screen.getByRole('navigation'))
  act(() => vi.advanceTimersByTime(199))
  expect(screen.getByRole('tooltip')).toBeInTheDocument()
  act(() => vi.advanceTimersByTime(1))
  expect(screen.queryByRole('tooltip')).toBeNull()
})

it('提示随锚点翻转到可用屏幕内，提供空正文替代，并支持关闭与卸载', () => {
  const node = document.createElement('button')
  let box = rect(window.innerWidth - 20, window.innerHeight + 20)
  const rectSpy = vi.spyOn(node, 'getBoundingClientRect').mockImplementation(() => box)
  const props = {
    anchorRef: { current: node },
    summary: '',
    sender: 'user' as const,
    sessionTitle: '总账',
    timeLabel: '09:10',
    fallbackLabel: '批量任务',
    onClose: vi.fn(),
    onStateChange: vi.fn(),
  }
  const view = render(<TimelineTip {...props} open />)
  const tip = screen.getByRole('tooltip')
  expect(tip).toHaveTextContent('批量任务')
  expect(tip).toHaveAttribute('data-state', 'edge-clamped')
  expect(parseInt(tip.style.left)).toBeLessThan(box.left)
  box = rect(20, 50)
  fireEvent.resize(window)
  expect(tip).toHaveAttribute('data-state', 'visible')
  expect(parseInt(tip.style.left)).toBe(box.right + 8)
  box = rect(-200, -200)
  fireEvent.scroll(window)
  expect(tip.style.top).toBe('8px')
  expect(tip.style.left).toBe('8px')
  fireEvent.keyDown(window, { key: 'Escape' })
  expect(props.onClose).toHaveBeenCalledOnce()
  view.rerender(<TimelineTip {...props} open={false} />)
  expect(props.onStateChange).toHaveBeenLastCalledWith('hidden')
  expect(screen.queryByRole('tooltip')).toBeNull()
  const calls = rectSpy.mock.calls.length
  fireEvent.resize(window)
  expect(rectSpy).toHaveBeenCalledTimes(calls)
})

it('单会话轨道的点击和提示分别映射到对应的消息，不改变主动选中的刻度', () => {
  const messages: Message[] = ['a', 'b'].map((id, i) => ({
    id,
    sessionId: 'root',
    at: i + 1,
    text: '单条' + id,
    status: 'done',
    role: i ? 'agent' : 'user',
  }))
  const jump = vi.fn()
  render(<Timeline messages={messages} active={0} onJump={jump} />)
  const rail = screen.getByLabelText('消息时间轴')
  const [a, b] = within(rail).getAllByRole('button')
  expect(a).toHaveClass('is-current')
  vi.spyOn(a, 'getBoundingClientRect').mockReturnValue(rect(10, 20))
  vi.spyOn(b, 'getBoundingClientRect').mockReturnValue(rect(10, 40))
  fireEvent.click(rail, { clientY: 41 })
  expect(jump).toHaveBeenLastCalledWith(1)
  act(() => b.focus())
  expect(screen.getByRole('tooltip')).toHaveTextContent('单条b')
  fireEvent.keyDown(b, { key: 'Escape' })
  expect(screen.queryByRole('tooltip')).toBeNull()
  expect(a).toHaveClass('is-current')
})

it('祖先和换会话时暂存消息共用位置时，同一会话仍只有一组且键盘顺序和跳转一致', () => {
  const onJump = vi.fn()
  render(<TimelineGroups
    messages={[msg('a', 'root', 1), { ...msg('b', 'child', 2), sessionOrder: 0 }, msg('c', 'root', 3)]}
    currentSessionId="root"
    onJump={onJump}
  />)
  const [first, second, other] = within(screen.getByRole('navigation')).getAllByRole('button')
  expect(first.parentElement).toBe(second.parentElement)
  expect(other.parentElement).not.toBe(first.parentElement)
  act(() => first.focus())
  fireEvent.keyDown(first, { key: 'ArrowDown' })
  expect(second).toHaveFocus()
  fireEvent.click(second)
  expect(onJump).toHaveBeenCalledExactlyOnceWith('c')
})
