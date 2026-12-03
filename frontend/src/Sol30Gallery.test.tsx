import { act, fireEvent, render, screen, within } from '@testing-library/react'
import type { Root } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'

const boot = vi.hoisted(() => ({ root: null as Root | null }))
vi.mock('react-dom/client', async (load) => {
  const actual = await load<typeof import('react-dom/client')>()
  return {
    ...actual,
    createRoot: (...args: Parameters<typeof actual.createRoot>) => {
      boot.root = actual.createRoot(...args)
      return boot.root
    },
  }
})
vi.mock('./app', () => ({ default: () => <p>聊天应用</p> }))

afterEach(() => vi.useRealTimers())

function example(name: string) {
  return within(screen.getByRole('heading', { name }).closest('section')!)
}

it('画廊切换页面和消息来源，预览遵循悬停延迟、移出宽限与键盘关闭', async () => {
  vi.useFakeTimers()
  const originalHash = location.hash
  const mounting = document.createElement('div')
  mounting.id = 'root'
  document.body.append(mounting)
  location.hash = '#gallery'
  try {
    await act(async () => { await import('./main') })
    const pages = within(screen.getByRole('navigation', { name: '页面' }))
    fireEvent.click(pages.getByRole('button', { name: '工作台' }))
    expect(pages.getByRole('button', { name: '工作台' })).toHaveClass('is-active')
    fireEvent.click(pages.getByRole('button', { name: '对话' }))
    expect(pages.getByRole('button', { name: '对话' })).toHaveClass('is-active')

    const local = example('TimelineGroups 单会话')
    const ancestor = example('TimelineGroups 当前 + 上级会话')
    const localTick = local.getAllByRole('button')[1]
    const ancestorTick = ancestor.getAllByRole('button')[0]
    fireEvent.click(localTick)
    expect(localTick).toHaveAttribute('aria-current', 'true')
    expect(local.getByText('onJump: g2')).toBeVisible()
    fireEvent.click(ancestorTick)
    expect(ancestorTick).toHaveAttribute('aria-current', 'true')
    expect(ancestor.getByText('onJump: p1')).toBeVisible()
    expect(localTick).toHaveAttribute('aria-current', 'true')

    const tips = example('TimelineTip 消息预览')
    const keyboard = tips.getByRole('button', { name: '键盘 focus 示例刻度' })
    const edge = tips.getByRole('button', { name: 'edge clamp 示例刻度' })
    fireEvent.mouseEnter(keyboard)
    act(() => { vi.advanceTimersByTime(119) })
    expect(screen.queryByRole('tooltip')).toBeNull()
    act(() => { vi.advanceTimersByTime(1) })
    expect(screen.getByRole('tooltip')).toHaveTextContent('14:20')
    expect(keyboard).toHaveAttribute('aria-describedby', 'timeline-tip')
    fireEvent.mouseLeave(keyboard)
    act(() => { vi.advanceTimersByTime(199) })
    expect(screen.getByRole('tooltip')).toBeVisible()
    act(() => { vi.advanceTimersByTime(1) })
    expect(screen.queryByRole('tooltip')).toBeNull()

    fireEvent.mouseEnter(edge)
    act(() => { vi.advanceTimersByTime(120) })
    expect(screen.getByRole('tooltip')).toHaveTextContent('14:22')
    fireEvent.mouseLeave(edge)
    act(() => edge.focus())
    act(() => { vi.advanceTimersByTime(200) })
    expect(screen.getByRole('tooltip')).toBeVisible()
    act(() => edge.blur())
    act(() => { vi.advanceTimersByTime(200) })
    expect(screen.queryByRole('tooltip')).toBeNull()
    act(() => keyboard.focus())
    expect(screen.getByRole('tooltip')).toBeVisible()
    fireEvent.keyDown(keyboard, { key: 'Escape' })
    expect(screen.queryByRole('tooltip')).toBeNull()
    act(() => keyboard.blur())
    act(() => { vi.advanceTimersByTime(200) })

    const form = example('CardBlock')
    fireEvent.change(form.getByRole('combobox'), { target: { value: 'B · 联网抓取' } })
    expect(form.getByRole('combobox')).toHaveValue('B · 联网抓取')
    fireEvent.click(form.getByRole('button', { name: '取消' }))
    expect(form.getByRole('combobox')).toHaveValue('')
    expect(example('MetricsDashboard').getByText('81.2k')).toBeVisible()
    expect(example('MetricsDashboard states').getByText('窗口内暂无指标')).toBeVisible()
  } finally {
    await act(async () => boot.root?.unmount())
    mounting.remove()
    location.hash = originalHash
  }
})

it('renders the standalone gallery states and keeps its example controls interactive', async () => {
  const { default: ComponentGallery } = await import('./gallery')
  render(<ComponentGallery />)
  expect(screen.getByRole('heading', { name: 'React 组件画廊' })).toBeVisible()
  expect(screen.getByText('加载中…')).toBeVisible()
  const retry = screen.getAllByRole('button', { name: '重试' })
  fireEvent.click(retry[0])
  expect(screen.getByText('加载失败')).toBeVisible()
  expect(screen.getByText('暂无进行中任务')).toBeVisible()
  expect(screen.getAllByRole('textbox', { name: '消息输入框' })).toHaveLength(2)
  const keyboardTick = screen.getByRole('button', { name: '键盘 focus 示例刻度' })
  act(() => keyboardTick.focus())
  expect(screen.getByRole('tooltip')).toHaveTextContent('14:20')
  fireEvent.keyDown(keyboardTick, { key: 'Escape' })
  expect(screen.queryByRole('tooltip')).toBeNull()
})
