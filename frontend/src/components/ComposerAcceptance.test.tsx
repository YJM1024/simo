import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { Composer } from './library'

const modeKey = 'simo.composer.sendMode'

function composerProps() {
  return { onSend: vi.fn().mockResolvedValue(undefined), onStop: vi.fn(), disabled: false, streaming: false }
}

afterEach(() => {
  cleanup()
  localStorage.clear()
  vi.unstubAllGlobals()
})

it.each([
  ['enter', {}, true],
  ['enter', { shiftKey: true }, false],
  ['enter', { ctrlKey: true }, true],
  ['enter', { metaKey: true }, true],
  ['shift-enter', {}, false],
  ['shift-enter', { shiftKey: true }, true],
  ['shift-enter', { ctrlKey: true }, true],
  ['shift-enter', { metaKey: true }, true],
] as const)('发送模式 %s 下按 Enter %j，发送=%s', async (mode, modifiers, sends) => {
  localStorage.setItem(modeKey, mode)
  const props = composerProps()
  render(<Composer {...props} />)
  const input = screen.getByRole('textbox', { name: '消息输入框' })
  fireEvent.change(input, { target: { value: '续写核对结果' } })
  expect(screen.getByRole('button', { name: /切换发送方式/ })).toHaveAttribute('aria-pressed', String(mode === 'shift-enter'))
  const keyNotCanceled = fireEvent.keyDown(input, { key: 'Enter', ...modifiers })
  expect(keyNotCanceled).toBe(!sends)
  if (sends) {
    await waitFor(() => expect(props.onSend).toHaveBeenCalledExactlyOnceWith('续写核对结果'))
    expect(input).toHaveValue('')
  } else {
    expect(props.onSend).not.toHaveBeenCalled()
    expect(input).toHaveValue('续写核对结果')
  }
})

it('长输入发送失败后原文完整保留，在途期间快捷键与按钮不能重复提交', async () => {
  const props = composerProps()
  let rejectFirst!: (error: Error) => void
  props.onSend.mockReturnValueOnce(new Promise<void>((_, reject) => { rejectFirst = reject }))
  render(<Composer {...props} />)
  const input = screen.getByRole('textbox', { name: '消息输入框' })
  const sendButton = screen.getByRole('button', { name: '发送' })
  const text = '核'.repeat(5000)
  fireEvent.change(input, { target: { value: text } })
  expect(input).toHaveValue(text)
  fireEvent.keyDown(input, { key: 'Enter' })
  expect(sendButton).toBeDisabled()
  fireEvent.change(input, { target: { value: '后续输入' } })
  fireEvent.keyDown(input, { key: 'Enter', ctrlKey: true })
  fireEvent.click(sendButton)
  expect(props.onSend).toHaveBeenCalledExactlyOnceWith(text)
  await act(async () => { rejectFirst(new Error('请求未完成')) })
  expect(screen.getByRole('alert')).toHaveTextContent('请求未完成')
  expect(input).toHaveValue(text)
  fireEvent.click(sendButton)
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  expect(props.onSend.mock.calls).toEqual([[text], [text]])
  expect(input).toHaveValue('')
})

it('发送模式同步一次，其他实例按新模式操作，卸载重开读取保存值', async () => {
  class TestChannel extends EventTarget {
    static channels = new Set<TestChannel>()
    static broadcasts = vi.fn()
    constructor(readonly name: string) {
      super()
      TestChannel.channels.add(this)
    }
    postMessage(mode: string) {
      TestChannel.broadcasts(this.name, mode)
      for (const peer of TestChannel.channels) {
        if (peer !== this && peer.name === this.name) peer.dispatchEvent(new MessageEvent('message', { data: mode }))
      }
    }
    close() { TestChannel.channels.delete(this) }
  }
  vi.stubGlobal('BroadcastChannel', TestChannel)
  const sender = render(<Composer {...composerProps()} />)
  const peer = composerProps()
  const receiver = render(<Composer {...peer} />)
  fireEvent.click(within(sender.container).getByRole('button', { name: /切换发送方式/ }))
  expect(within(receiver.container).getByRole('button', { name: /当前 Shift\+Enter 发送/ })).toHaveAttribute('aria-pressed', 'true')
  expect(TestChannel.broadcasts).toHaveBeenCalledExactlyOnceWith('simo.composer.sendMode.v1', 'shift-enter')
  expect(localStorage.getItem(modeKey)).toBe('shift-enter')
  const input = within(receiver.container).getByRole('textbox', { name: '消息输入框' })
  fireEvent.change(input, { target: { value: '另一个标签的输入' } })
  fireEvent.keyDown(input, { key: 'Enter' })
  expect(peer.onSend).not.toHaveBeenCalled()
  fireEvent.keyDown(input, { key: 'Enter', shiftKey: true })
  await waitFor(() => expect(peer.onSend).toHaveBeenCalledExactlyOnceWith('另一个标签的输入'))
  sender.unmount()
  receiver.unmount()
  expect(TestChannel.channels.size).toBe(0)
  const reopened = render(<Composer {...composerProps()} />)
  expect(reopened.getByRole('button', { name: /当前 Shift\+Enter 发送/ })).toHaveAttribute('aria-pressed', 'true')
})

it('发送模式的广播构造失败时仍接受 storage 更新并保存本地切换', () => {
  vi.stubGlobal('BroadcastChannel', class {
    constructor() { throw new Error('标签通道不可用') }
  })
  render(<Composer {...composerProps()} />)
  act(() => window.dispatchEvent(new StorageEvent('storage', { key: modeKey, newValue: 'shift-enter' })))
  const button = screen.getByRole('button', { name: /当前 Shift\+Enter 发送/ })
  expect(button).toHaveAttribute('aria-pressed', 'true')
  fireEvent.click(button)
  expect(button).toHaveAttribute('aria-pressed', 'false')
  expect(localStorage.getItem(modeKey)).toBe('enter')
})

it.each([{ ctrlKey: true }, { metaKey: true }])('Ctrl/⌘+Shift+M 聚焦消息输入框（%j）', modifiers => {
  render(<Composer {...composerProps()} />)
  fireEvent.keyDown(window, { key: 'm', shiftKey: true, ...modifiers })
  expect(screen.getByRole('textbox', { name: '消息输入框' })).toHaveFocus()
})

it('Escape stops a live response, but does not stop while a dialog is open', () => {
  const props = { ...composerProps(), streaming: true }
  const view = render(<Composer {...props} />)
  fireEvent.keyDown(window, { key: 'Escape' })
  expect(props.onStop).toHaveBeenCalledOnce()
  props.onStop.mockClear()
  view.rerender(<div><div role="dialog"><Composer {...props} /></div></div>)
  fireEvent.keyDown(window, { key: 'Escape' })
  expect(props.onStop).not.toHaveBeenCalled()
})
