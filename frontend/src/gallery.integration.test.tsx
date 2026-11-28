import { act, fireEvent, screen, within } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import type { Root } from 'react-dom/client'

// Keep bootstrap, React's StrictMode, and registered components real. Capture only
// the application root so the test can unmount the browser entry point cleanly.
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

it('组件画廊入口挂载已登记的聊天与工作台组件，两个时间轴各记录正确来源', async () => {
  const originalHash = location.hash
  const mounting = document.createElement('div')
  mounting.id = 'root'
  document.body.append(mounting)
  location.hash = '#gallery'
  try {
    await act(async () => {
      await import('./main')
    })
    expect(screen.getByRole('heading', { name: 'React 组件画廊' })).toBeVisible()
    const section = (name: string) => within(screen.getByRole('heading', { name }).closest('section')!)
    const tabs = within(screen.getByRole('navigation', { name: '页面' }))
    fireEvent.click(tabs.getByRole('button', { name: '工作台' }))
    expect(tabs.getByRole('button', { name: '工作台' })).toHaveClass('is-active')
    fireEvent.click(tabs.getByRole('button', { name: '对话' }))
    expect(tabs.getByRole('button', { name: '对话' })).toHaveClass('is-active')
    const single = section('TimelineGroups 单会话')
    const localBars = single.getAllByRole('button')
    fireEvent.click(localBars[1])
    expect(single.getByText('onJump: g2')).toBeVisible()
    expect(localBars[1]).toHaveAttribute('aria-current', 'true')
    const mixed = section('TimelineGroups 当前 + 上级会话')
    const mixedBars = mixed.getAllByRole('button')
    fireEvent.click(mixedBars[0])
    expect(mixed.getByText('onJump: p1')).toBeVisible()
    expect(mixedBars[0]).toHaveAttribute('aria-current', 'true')
    act(() => mixedBars[0].focus())
    expect(screen.getByRole('tooltip')).toHaveTextContent('上级会话消息')
    fireEvent.keyDown(mixedBars[0], { key: 'Escape' })
    expect(screen.queryByRole('tooltip')).toBeNull()
    const form = section('CardBlock')
    fireEvent.change(form.getByRole('combobox'), { target: { value: 'A · 使用 workspace csv' } })
    expect(form.getByRole('combobox')).toHaveValue('A · 使用 workspace csv')
    fireEvent.click(form.getByRole('button', { name: '取消' }))
    expect(form.getByRole('combobox')).toHaveValue('')
    expect(section('MetricsDashboard').getByText('81.2k')).toBeVisible()
  } finally {
    await act(async () => boot.root?.unmount())
    mounting.remove()
    location.hash = originalHash
  }
})
