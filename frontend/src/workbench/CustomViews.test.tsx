import { fireEvent, render, screen, within, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, it, expect, vi } from 'vitest'
import { CustomViews } from './CustomViews'
import { makeView } from './view-model'

const stubs = vi.hoisted(() => ({ read: vi.fn(), write: vi.fn(), files: vi.fn() }))
vi.mock('./view-model', async (original) => ({
  ...(await original<typeof import('./view-model')>()),
  viewRequest: stubs.read,
  executeViewAction: stubs.write,
}))
vi.mock('../fileApi', () => ({ listSessionFiles: stubs.files }))
let name = '',
  version = 0,
  failList = false,
  failDetail = false
const file = {
  id: 'file-upload-1',
  kind: 'upload',
  name: '图.png',
  mime: 'image/png',
  previewUrl: '/api/uploads/1?preview=1',
}
beforeEach(() => {
  name = ''
  version = 0
  failList = false
  failDetail = false
  stubs.files.mockReset().mockResolvedValue([file])
  stubs.read.mockReset().mockImplementation(async (url: string) => {
    const path = url.split('?')[0]
    if (path === '/api/views') {
      if (failList) throw Error('列表无权访问')
      return { views: name ? [{ id: 'view-x', title: name, version }] : [] }
    }
    if (failDetail) throw Error('当前视图不可用')
    if (path.endsWith('/versions'))
      return { versions: Array.from({ length: version }, (_, i) => ({ version: i + 1 })) }
    if (path.endsWith('/render-state'))
      return { sessionId: 's', version, bindings: [{ blockId: 'download', status: 'not_bound' }] }
    return {
      sessionId: 's',
      version,
      schema: {
        ...makeView('s', name, ['image', 'text'], '说明'),
        layout: {
          kind: 'grid',
          columns: 2,
          areas: [
            { block: 'image', colSpan: 1 },
            { block: 'download', colSpan: 1 },
          ],
        },
        blocks: [
          { id: 'image', type: 'image', props: { alt: '图', src: 'attachment:1' } },
          {
            id: 'download',
            type: 'action',
            props: { label: '取文件' },
            actions: [{ id: '下载', action: 'file.download', confirm: 'always', args: { id: '1' } }],
          },
        ],
      },
    }
  })
  stubs.write.mockReset().mockImplementation(async (_s, action, args) => {
    if (action === 'file.download') return { data: { url: '/api/uploads/1' } }
    if (args.mode === 'create') name = args.schema.title
    if (args.mode === 'patch') name = args.patch.ops[0].title
    if (action === 'ui.view.rollback') name = '原名称'
    version++
    return { data: { pageId: 'view-x' } }
  })
})
afterEach(() => vi.restoreAllMocks())
it('创建表单筛选图片和限制空名称，错误保留输入后可以重试', async () => {
  const chat = vi.fn()
  render(<CustomViews sessionId="s" goToChat={chat} />)
  await screen.findByText('当前会话还没有自定义视图。')
  fireEvent.click(screen.getByText('用对话设计'))
  expect(chat).toHaveBeenCalledOnce()
  fireEvent.click(screen.getByText('新建视图'))
  const form = within(screen.getByRole('form', { name: '新建自定义视图' }))
  fireEvent.click(form.getByLabelText('任务看板'))
  expect((form.getByRole('button', { name: '保存视图' }) as HTMLButtonElement).disabled).toBe(true)
  for (const label of ['文本', '图片', '选项问题', '会话文件']) fireEvent.click(form.getByLabelText(label))
  fireEvent.change(form.getByLabelText('视图名称'), { target: { value: '原名称' } })
  fireEvent.change(form.getByLabelText('正文'), { target: { value: '介绍' } })
  fireEvent.change(form.getByLabelText('问题'), { target: { value: '处理？' } })
  fireEvent.change(form.getByLabelText('选项（以逗号分隔）'), { target: { value: '今天,明天' } })
  await form.findByText('图.png')
  fireEvent.change(form.getByLabelText('会话图片'), { target: { value: 'attachment:file-upload-1' } })
  stubs.write.mockRejectedValueOnce(Error('写入失败'))
  fireEvent.click(form.getByText('保存视图'))
  await form.findByText('写入失败')
  fireEvent.click(form.getByText('保存视图'))
  await screen.findByRole('heading', { name: '原名称' })
  expect(stubs.write.mock.calls[0][2].schema.blocks.map((b: { type: string }) => b.type)).toEqual([
    'text',
    'image',
    'ask',
    'deliverable',
  ])
  expect((screen.getByRole('img', { name: '图' }) as HTMLImageElement).src).toContain('/api/uploads/1')
})

it('刷新、取消更名、并发冲突反馈和版本恢复均使用当前版本', async () => {
  name = '原名称'
  version = 1
  render(<CustomViews sessionId="s" goToChat={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name }))
  await screen.findByRole('heading', { name })
  fireEvent.click(screen.getByText('更名'))
  fireEvent.click(screen.getByText('取消'))
  fireEvent.click(screen.getByText('更名'))
  fireEvent.change(screen.getByLabelText('新名称'), { target: { value: '修订' } })
  stubs.write.mockRejectedValueOnce(Error('版本冲突'))
  fireEvent.click(screen.getByText('保存更名'))
  await screen.findByText('版本冲突')
  fireEvent.click(screen.getByText('保存更名'))
  await screen.findByRole('heading', { name: '修订' })
  expect(stubs.write.mock.calls[1][2].baseVersion).toBe(1)
  fireEvent.change(screen.getByLabelText('历史版本'), { target: { value: '1' } })
  fireEvent.click(screen.getByText('恢复版本'))
  await screen.findByRole('heading', { name: '原名称' })
  expect(stubs.write.mock.calls[2][2].baseVersion).toBe(2)
  const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
  fireEvent.click(screen.getByText('取文件'))
  expect(stubs.write).toHaveBeenCalledTimes(3)
  confirm.mockReturnValue(true)
  fireEvent.click(screen.getByText('取文件'))
  await screen.findByRole('link', { name: '下载文件' })
  expect(stubs.write.mock.calls[3][2].source.blockId).toBe('download')
  stubs.write.mockResolvedValueOnce({ data: { url: 'https://example.org/untrusted' } })
  fireEvent.click(screen.getByText('取文件'))
  await screen.findByText('文件地址不可用')
  failDetail = true
  fireEvent.click(screen.getByText('刷新视图'))
  await screen.findByText('重试视图')
  failDetail = false
  fireEvent.click(screen.getByText('重试视图'))
  await screen.findByText('刷新视图')
})

it('详情与绑定版本不同拒绝混合，列表重试、取消与图片索引错误可见', async () => {
  failList = true
  name = '已有'
  version = 1
  render(<CustomViews sessionId="s" goToChat={() => {}} />)
  await screen.findByText('重试列表')
  failList = false
  fireEvent.click(screen.getByText('重试列表'))
  await screen.findByText('已有')
  stubs.read.mockImplementationOnce(async () => ({
    sessionId: 'other',
    version: 1,
    schema: makeView('other', '其他', ['text']),
  }))
  fireEvent.click(screen.getByText('已有'))
  await screen.findByText(/会话或视图版本已变化/)
  fireEvent.click(screen.getByText('新建视图'))
  stubs.files.mockRejectedValueOnce(Error('图片未授权'))
  fireEvent.click(screen.getByLabelText('图片'))
  await screen.findByText('图片未授权')
  fireEvent.click(screen.getByText('取消'))
  await waitFor(() => expect(screen.queryByLabelText('视图名称')).toBeNull())
})

it('保留其他块，图片目录读取失败时在该块反馈并可重试', async () => {
  name = '附图视图'
  version = 1
  stubs.files.mockRejectedValueOnce(Error('没有访问文件的权限'))
  render(<CustomViews sessionId="s" goToChat={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name }))
  const view = await screen.findByRole('region', { name: '视图内容' })
  const image = within(view.querySelector('[data-block-type="image"]') as HTMLElement)
  expect(await image.findByRole('alert')).toHaveTextContent('没有访问文件的权限')
  expect(image.queryByText(/无可用图片/)).toBeNull()
  expect(within(view).getByRole('button', { name: '取文件' })).toBeEnabled()
  fireEvent.click(image.getByRole('button', { name: '重试读取图片' }))
  expect(await image.findByRole('img', { name: '图' })).toBeVisible()
  expect(image.queryByRole('alert')).toBeNull()
  expect(stubs.write).not.toHaveBeenCalled()
})
