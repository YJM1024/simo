import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { Message } from '../types'
import { MessageItem, renderFileMarkdown } from './library'

afterEach(cleanup)

const reply: Message = {
  id: 'reply', sessionId: 'main', role: 'agent', status: 'streaming', at: 1, text: '',
}

it.each([
  ['**预计周五', '**预计周五交付**', 'strong', '预计周五交付'],
  ['~~周五', '~~周五~~，改为周六', 'del', '周五'],
  ['运行 `simo', '运行 `simo status`', 'code', 'simo status'],
])('流式回复先完整展示未闭合的「%s」，补齐后再按标记显示', (partial, completed, tag, label) => {
  const onAction = vi.fn()
  const view = render(<MessageItem message={{ ...reply, text: partial }} onCardAction={onAction} />)
  expect(screen.getByText(partial)).toBeVisible()
  expect(screen.getByRole('article').querySelector(tag)).toBeNull()

  view.rerender(<MessageItem message={{ ...reply, status: 'done', text: completed }} onCardAction={onAction} />)
  expect(screen.getByText(label).tagName.toLowerCase()).toBe(tag)
  expect(screen.getAllByRole('article')).toHaveLength(1)
  expect(screen.queryByText(partial)).toBeNull()
})

it('回复中的命令示例原样保留代码内星号，由外侧标记决定强调的范围', () => {
  const text = '请核对 **示例 `**` 的结果**，最后提交。'
  render(<MessageItem message={{ ...reply, text, status: 'done' }} onCardAction={vi.fn()} />)
  const code = screen.getByText('**')
  expect(code.tagName).toBe('CODE')
  expect(code.closest('strong')?.textContent).toBe('示例 ** 的结果')
  expect(screen.getByRole('article')).toHaveTextContent('请核对 示例 ** 的结果，最后提交。')
})

it('交付的 Markdown 文件保留标题层级、正文和代码块中的标题原文', () => {
  const document = ['# 交付说明', '本次交付的文件。', '### **复核**步骤', '```text', '# 字面标题', '```'].join('\n')
  render(<article aria-label="文件内容">{renderFileMarkdown(document)}</article>)
  const preview = within(screen.getByRole('article', { name: '文件内容' }))
  expect(preview.getByRole('heading', { name: '交付说明', level: 1 })).toBeVisible()
  expect(preview.getByRole('heading', { level: 3 })).toHaveTextContent('复核步骤')
  expect(preview.getByText('本次交付的文件。').tagName).toBe('P')
  expect(preview.getByText('# 字面标题').parentElement?.tagName).toBe('PRE')
  expect(preview.getAllByRole('heading')).toHaveLength(2)
})
