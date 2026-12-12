import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { CustomViews } from './CustomViews'
import { WorkbenchSummary } from './WorkbenchSummary'
import { makeView, type ViewSchema } from './view-model'
import type { Session, StatsBucket } from '../types'

afterEach(() => vi.unstubAllGlobals())
function installAPI(initial?: ViewSchema) {
  const versions: ViewSchema[] = initial ? [initial] : []
  const actions: { name: string; input: Record<string, unknown> }[] = []
  let fail = '',
    failBinding = false
  const records: Record<string, unknown> = { kanban: [{ id: 't', title: '核对凭证', status: 'done' }] }
  const files = [
    {
      id: 'file-upload-1',
      name: '单据.png',
      mime: 'image/png',
      kind: 'upload',
      previewUrl: '/api/uploads/1?preview=1',
    },
  ]
  const fn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = new URL(String(input), 'http://localhost')
    const json = (value: unknown, status = 200) =>
      new Response(JSON.stringify(value), { status, headers: { 'content-type': 'application/json' } })
    if (fail && path.pathname === fail)
      return json({ ok: false, error: { message: '当前操作权限不足' } }, 403)
    if (path.pathname.startsWith('/api/actions/')) {
      const name = path.pathname.split('/').at(-1)!
      const args = JSON.parse(String(init?.body))
      actions.push({ name, input: args })
      if (name === 'ui.set_view' && args.mode === 'create') versions.push(args.schema)
      if (name === 'ui.set_view' && args.mode === 'patch')
        versions.push({ ...versions.at(-1)!, title: args.patch.ops[0].title })
      if (name === 'ui.view.rollback') versions.push(versions[args.targetVersion - 1])
      if (name === 'file.download' || name === 'file.preview')
        return json({ ok: true, data: { url: '/api/uploads/1' } })
      return json({ ok: true, data: { pageId: 'view-cases', version: versions.length } })
    }
    const schema = versions.at(-1)
    if (path.pathname === '/api/views')
      return json({
        views: schema ? [{ id: 'view-cases', title: schema.title, version: versions.length }] : [],
      })
    if (path.pathname.endsWith('/versions'))
      return json({ versions: versions.map((_, i) => ({ version: i + 1 })) })
    if (path.pathname.endsWith('/render-state'))
      return json({
        sessionId: 'child',
        version: versions.length,
        bindings: schema?.blocks.map((b) => ({
          blockId: b.id,
          status: b.data ? (failBinding ? 'denied' : 'ready') : 'not_bound',
          data: records[b.type],
        })),
      })
    if (path.pathname === '/api/sessions/child/files') return json({ files })
    return json({ sessionId: 'child', version: versions.length, schema })
  })
  vi.stubGlobal('fetch', fn)
  return {
    versions,
    actions,
    records,
    fetch: fn,
    deny: (path: string) => {
      fail = path
    },
    denyBinding: () => {
      failBinding = true
    },
  }
}

it('从空态创建、读取同会话任务、更名、恢复历史，再挂载仍能打开同一视图', async () => {
  const api = installAPI(),
    chat = vi.fn(),
    view = render(<CustomViews sessionId="child" goToChat={chat} />)
  await screen.findByText('当前会话还没有自定义视图。')
  fireEvent.click(screen.getByRole('button', { name: '用对话设计' }))
  expect(chat.mock.calls[0][0]).toContain('自定义视图')
  fireEvent.click(screen.getByRole('button', { name: '新建视图' }))
  fireEvent.change(screen.getByLabelText('视图名称'), { target: { value: '月末核对' } })
  fireEvent.click(screen.getByRole('button', { name: '保存视图' }))
  await screen.findByRole('heading', { name: '月末核对' })
  expect(await screen.findByText('核对凭证')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '更名' }))
  fireEvent.change(screen.getByLabelText('新名称'), { target: { value: '核对二版' } })
  fireEvent.click(screen.getByRole('button', { name: '保存更名' }))
  await screen.findByRole('heading', { name: '核对二版' })
  fireEvent.change(screen.getByLabelText('历史版本'), { target: { value: '1' } })
  fireEvent.click(screen.getByRole('button', { name: '恢复版本' }))
  await screen.findByRole('heading', { name: '月末核对' })
  expect(api.versions.map((v) => v.title)).toEqual(['月末核对', '核对二版', '月末核对'])
  expect(api.actions.map((a) => a.input.sessionId)).toEqual(['child', 'child', 'child'])
  expect(api.actions[2].input.baseVersion).toBe(2)
  view.unmount()
  render(<CustomViews sessionId="child" goToChat={chat} />)
  fireEvent.click(await screen.findByRole('button', { name: '月末核对' }))
  await screen.findByText('版本 3', { selector: 'span' })
})

it('请求失败可重试，块级无权限不妨碍页面详情和对话入口', async () => {
  const api = installAPI(makeView('child', '我的视图', ['kanban', 'text'], '文字说明'))
  api.deny('/api/views')
  const chat = vi.fn()
  render(<CustomViews sessionId="child" goToChat={chat} />)
  expect((await screen.findByRole('alert')).textContent).toContain('权限不足')
  api.deny('')
  api.denyBinding()
  fireEvent.click(screen.getByRole('button', { name: '重试列表' }))
  fireEvent.click(await screen.findByRole('button', { name: '我的视图' }))
  await screen.findByText('此会话无权读取此块')
  expect(screen.getByText('文字说明')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '在对话中继续' }))
  expect(chat).toHaveBeenCalledTimes(1)
  api.deny('/api/views/view-cases/render-state')
  fireEvent.click(screen.getByRole('button', { name: '刷新视图' }))
  await screen.findByRole('button', { name: '重试视图' })
  api.deny('')
  fireEvent.click(screen.getByRole('button', { name: '重试视图' }))
  await screen.findByText('文字说明')
})

it('用户操作关联到准确会话、视图与块，拒绝的动作显示错误并可再次提交', async () => {
  const api = installAPI(makeView('child', '待办', ['ask', 'form'], '', '处理？', '同意,拒绝'))
  render(<CustomViews sessionId="child" goToChat={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: '待办' }))
  await screen.findByText('处理？')
  api.deny('/api/actions/chat.send')
  fireEvent.click(screen.getByRole('button', { name: '同意' }))
  expect((await screen.findByRole('alert')).textContent).toContain('权限不足')
  api.deny('')
  fireEvent.click(screen.getByRole('button', { name: '拒绝' }))
  await waitFor(() => expect(api.actions).toHaveLength(1))
  expect(api.actions[0].input).toEqual({
    sessionId: 'child',
    text: '拒绝',
    source: { kind: 'view', pageId: 'view-cases', blockId: 'question', actionId: '回复' },
  })
  await screen.findByRole('button', { name: '同意' })
  const form = screen.getByLabelText('发送到本会话')
  fireEvent.change(form, { target: { value: '已收到' } })
  fireEvent.click(screen.getByRole('button', { name: '提交' }))
  await waitFor(() => expect(api.actions[1].input.text).toBe('已收到'))
})

it('统计及最近活动各自展示加载、失败与恢复，没有假空图；最近时间与打开的会话一致', async () => {
  const session = (id: string, createdAt: number): Session => ({
    id,
    title: id,
    parentId: '',
    createdAt,
    pinned: false,
    archived: false,
  })
  const props = {
    sessions: [session('甲', 100), session('乙', 200)],
    activeAt: { 甲: 300 },
    permissions: null,
    sessionLoading: false,
    sessionError: '',
    totals: { messages: 2, tasks: 1, tokens: 9 },
    buckets: [] as StatsBucket[],
    loading: true,
    error: '',
    retry: vi.fn(),
    retrySessions: vi.fn(),
    open: vi.fn(),
  }
  const view = render(<WorkbenchSummary {...props} />)
  expect(screen.queryByText('暂无统计数据')).toBeNull()
  view.rerender(<WorkbenchSummary {...props} loading={false} error="权限不足" sessionError="会话读取失败" />)
  expect(screen.queryByText('暂无最近活动')).toBeNull()
  fireEvent.click(within(screen.getByText('工作台加载失败').parentElement!).getByRole('button'))
  expect(props.retry).toHaveBeenCalled()
  const day = (n: number, text: string): StatsBucket =>
    ({ label: text, messages: n, tokens: 0, tasks: 0, start: 1, end: 2, value: n }) as StatsBucket
  view.rerender(
    <WorkbenchSummary {...props} loading={false} buckets={[day(2, '2026-01-01'), day(0, '2026-01-02')]} />
  )
  expect(screen.getByRole('img', { name: '每日消息统计' }).querySelectorAll('.bar')).toHaveLength(2)
  fireEvent.click(screen.getByRole('button', { name: /会话甲|会话 甲/ }))
  expect(props.open).toHaveBeenCalledWith('甲')
  view.rerender(<WorkbenchSummary {...props} sessions={[]} loading={false} />)
  expect(screen.getByText('暂无最近活动')).toBeTruthy()
  expect(screen.getByText('暂无统计数据')).toBeTruthy()
})

it('十三类块共用一个会话版本，表格分页、图像、文件和消息各使用自己的真实绑定', async () => {
  const api = installAPI(),
    tasks = [
      { id: 'req-2', title: '核对B', status: 'done', dependsOn: ['req-1'] },
      { id: 'req-1', title: '核对A', status: 'running' },
    ]
  Object.assign(api.records, {
    table: tasks,
    progress: { progress: 75 },
    dag: tasks,
    chat: [{ id: 'm1', role: '用户', text: '真实会话消息' }],
    timeline: [{ id: 'm1', text: '凭证到账', at: 3 }],
    deliverable: [{ id: 'file-upload-1', name: '单据.png' }],
    kanban: tasks,
  })
  const go = vi.fn()
  const { container } = render(<CustomViews sessionId="child" goToChat={go} />)
  await screen.findByText('当前会话还没有自定义视图。')
  fireEvent.click(screen.getByText('新建视图'))
  const form = within(screen.getByRole('form', { name: '新建自定义视图' }))
  fireEvent.change(form.getByLabelText('视图名称'), { target: { value: '全部内容' } })
  for (const checkbox of form.getAllByRole('checkbox'))
    if (!(checkbox as HTMLInputElement).checked) fireEvent.click(checkbox)
  fireEvent.change(form.getByLabelText('正文'), { target: { value: '检查 **金额**' } })
  fireEvent.change(form.getByLabelText('问题'), { target: { value: '如何处理？' } })
  fireEvent.change(form.getByLabelText('选项（以逗号分隔）'), { target: { value: '通过,重算' } })
  await form.findByText('单据.png')
  fireEvent.change(form.getByLabelText('会话图片'), { target: { value: 'attachment:file-upload-1' } })
  api.deny('/api/actions/ui.set_view')
  fireEvent.click(form.getByText('保存视图'))
  await form.findByText('当前操作权限不足')
  api.deny('')
  fireEvent.click(form.getByText('保存视图'))
  await screen.findByRole('heading', { name: '全部内容' })
  expect(container.querySelectorAll('[data-block-type]')).toHaveLength(13)
  const block = (type: string) =>
    within(container.querySelector<HTMLElement>('[data-block-type="' + type + '"]')!)
  expect(block('image').getByRole('img').getAttribute('src')).toBe('/api/uploads/1?preview=1')
  expect(block('progress').getByRole('progressbar').getAttribute('value')).toBe('75')
  expect(block('dag').getByText(/依赖 req-1/)).toBeTruthy()
  expect(block('chat').getByText(/真实会话消息/)).toBeTruthy()
  expect(block('timeline').getByText(/凭证到账/)).toBeTruthy()
  expect(block('markdown').getByText('金额').tagName).toBe('STRONG')
  expect(block('text').getByText('检查 **金额**')).toBeTruthy()
  const grid = block('table')
  fireEvent.click(grid.getByRole('button', { name: '任务' }))
  expect(grid.getAllByRole('row')[1].textContent).toContain('核对A')
  expect(block('kanban').getByText('核对B')).toBeTruthy()
  fireEvent.click(block('deliverable').getByText('预览'))
  expect((await screen.findByRole('link', { name: '打开文件预览' })).getAttribute('href')).toBe(
    '/api/uploads/1'
  )
  fireEvent.click(block('deliverable').getByText('下载'))
  await screen.findByRole('link', { name: '下载文件' })
  fireEvent.click(block('action').getByText('查看会话详情'))
  await screen.findByText(/pageId.*view-cases/)
  fireEvent.change(block('ask').getByLabelText('其他回答'), { target: { value: '补交附件' } })
  fireEvent.click(block('ask').getByText('提交回答'))
  await waitFor(() => expect(api.actions.at(-1)?.input.text).toBe('补交附件'))
  await screen.findByText('如何处理？')
  fireEvent.change(block('chat').getByLabelText('消息'), { target: { value: '已查' } })
  fireEvent.click(block('chat').getByText('发送消息'))
  await waitFor(() => expect(api.actions.at(-1)?.input.text).toBe('已查'))
})

it('来自会话视图的结构化输入、数字、选项在分页选择后按原行归属提交', async () => {
  const binding = { id: '行详情', action: 'task.get', args: { id: '$row.id' } }
  const schema: ViewSchema = {
    title: '分录',
    schemaVersion: 1,
    layout: { kind: 'rows' },
    blocks: [
      {
        id: 'list',
        type: 'table',
        props: { sortable: true, pageSize: 1, columns: [{ key: 'title', label: '备注' }] },
        data: { action: 'task.list' },
        actions: [binding],
      },
      {
        id: 'fields',
        type: 'form',
        props: {
          fields: [
            { name: 'count', type: 'number', label: '份数' },
            { name: 'day', type: 'date', label: '日期' },
            { name: 'accept', type: 'checkbox', label: '确认' },
            { name: 'kind', type: 'select', label: '品类', options: ['交通', '住宿'] },
          ],
        },
        actions: [
          {
            id: '提交',
            action: 'chat.send',
            args: { text: '$field.kind', extra: { qty: '$field.count', accept: '$field.accept' } },
          },
        ],
      },
      {
        id: 'bad',
        type: 'action',
        props: { label: '检查缺少字段' },
        actions: [{ id: '操作', action: 'task.get', args: { id: '$row.id' } }],
      },
    ],
  }
  const api = installAPI(schema)
  api.records.table = [
    { id: 'A', title: '第一笔' },
    { id: 'B', title: '第二笔' },
  ]
  render(<CustomViews sessionId="child" goToChat={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: '分录' }))
  await screen.findByRole('cell', { name: '第一笔' })
  fireEvent.click(screen.getByText('下一页'))
  fireEvent.click(screen.getByText('行详情'))
  await waitFor(() => expect(api.actions[0].input.id).toBe('B'))
  await screen.findByText('份数')
  fireEvent.change(screen.getByLabelText('份数'), { target: { value: '2' } })
  fireEvent.change(screen.getByLabelText('日期'), { target: { value: '2026-11-28' } })
  fireEvent.click(screen.getByLabelText('确认'))
  fireEvent.change(screen.getByLabelText('品类'), { target: { value: '住宿' } })
  fireEvent.click(screen.getByText('提交'))
  await waitFor(() => expect(api.actions[1].input.extra).toEqual({ qty: 2, accept: true }))
  await screen.findByText('检查缺少字段')
  fireEvent.click(screen.getByText('检查缺少字段'))
  await screen.findByText(/缺少动作所需的数据/)
})

it('取消或确认受控动作，错误文件链接不打开，图片越界回退描述，列表请求协议错误可恢复', async () => {
  const api = installAPI({
    schemaVersion: 1,
    title: '边界视图',
    layout: { kind: 'grid', columns: 2 },
    blocks: [
      { id: 'unknown', type: 'future-block' },
      { id: 'pic', type: 'image', props: { src: 'attachment:other', alt: '发票' } },
      {
        id: 'file',
        type: 'action',
        props: { label: '取收据' },
        actions: [{ id: '取收据', action: 'file.preview', args: { id: '1' }, confirm: 'always' }],
      },
    ],
  })
  const chat = vi.fn()
  const implementation = api.fetch.getMockImplementation()!
  api.fetch.mockImplementationOnce(async () => new Response('{}', { status: 403 }))
  render(<CustomViews sessionId="child" goToChat={chat} />)
  await screen.findByText(/没有权限查看或操作此视图/)
  fireEvent.click(screen.getByText('重试列表'))
  fireEvent.click(await screen.findByText('边界视图'))
  await screen.findByText('发票 · 无可用图片')
  expect(screen.getByText('此视图块暂不支持。')).toBeTruthy()
  const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
  fireEvent.click(screen.getByText('取收据'))
  expect(api.actions).toHaveLength(0)
  confirm.mockReturnValue(true)
  api.fetch.mockImplementationOnce(
    async () => new Response(JSON.stringify({ ok: true, data: { url: 'https://example.org/file' } }))
  )
  fireEvent.click(screen.getByText('取收据'))
  await screen.findByText('文件地址不可用')
  expect(screen.queryByRole('link')).toBeNull()
  api.fetch.mockImplementation(implementation)
  fireEvent.click(screen.getByText('取收据'))
  await screen.findByText('打开文件预览')
  confirm.mockRestore()
})

it('取消创建、更名后未保存的名称不会落入列表，切换离开图片选择不采用迟到响应', async () => {
  const api = installAPI(makeView('child', '收据', ['text'], '原文'))
  render(<CustomViews sessionId="child" goToChat={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: '收据' }))
  await screen.findByText('原文')
  fireEvent.click(screen.getByText('更名'))
  fireEvent.change(screen.getByLabelText('新名称'), { target: { value: '草稿' } })
  fireEvent.click(screen.getByRole('button', { name: '取消' }))
  expect(api.actions).toHaveLength(0)
  fireEvent.click(screen.getByText('新建视图'))
  const editor = within(screen.getByRole('form', { name: '新建自定义视图' }))
  api.deny('/api/sessions/child/files')
  fireEvent.click(editor.getByLabelText('图片'))
  await editor.findByRole('alert')
  fireEvent.click(editor.getByText('取消'))
  expect(screen.queryByRole('form', { name: '新建自定义视图' })).toBeNull()
  expect(api.versions.map((v) => v.title)).toEqual(['收据'])
})

it('同会话的新用户消息由已声明的实时绑定显示，其他会话的消息不刷新', async () => {
  const { publishViewChange } = await import('./view-events')
  const { act } = await import('@testing-library/react')
  const schema = makeView('child', '实时消息', ['chat'])
  schema.blocks[0].data!.refresh = { on: ['ws:message.created'], maxEverySec: 1 }
  const api = installAPI(schema)
  api.records.chat = [{ id: 'old', text: '旧汇报' }]
  render(<CustomViews sessionId="child" goToChat={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: '实时消息' }))
  await screen.findByText('旧汇报')
  vi.useFakeTimers()
  try {
    api.records.chat = [
      { id: 'old', text: '旧汇报' },
      { id: 'new', text: '刚到的汇报' },
    ]
    await act(async () => {
      publishViewChange('other', 'message.created')
      vi.advanceTimersByTime(1200)
    })
    expect(screen.queryByText('刚到的汇报')).toBeNull()
    await act(async () => {
      publishViewChange('child', 'message.created')
      vi.advanceTimersByTime(1001)
    })
    expect(screen.getByText('刚到的汇报')).toBeTruthy()
    await act(async () => {
      publishViewChange('child', 'view.updated', 'view-cases')
    })
    expect(screen.getByText('旧汇报')).toBeTruthy()
  } finally {
    vi.useRealTimers()
  }
})

it('同会话图片接口的403可见，重试真实读取图片而且不新增视图版本', async () => {
  const api = installAPI(makeView('child', '预算凭证', ['text', 'image'], '只显示已有凭证', '', '', 'attachment:file-upload-1'))
  api.deny('/api/sessions/child/files')
  render(<CustomViews sessionId="child" goToChat={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: '预算凭证' }))
  const view = await screen.findByRole('region', { name: '视图内容' })
  const image = within(view.querySelector('[data-block-type="image"]') as HTMLElement)
  expect(await image.findByRole('alert')).toHaveTextContent('当前操作权限不足')
  expect(within(view).getByText('只显示已有凭证')).toBeVisible()
  expect(image.queryByText(/无可用图片/)).toBeNull()
  expect(image.queryByRole('img')).toBeNull()
  api.deny('')
  fireEvent.click(image.getByRole('button', { name: '重试读取图片' }))
  expect(await image.findByRole('img')).toHaveAttribute('src', '/api/uploads/1?preview=1')
  expect(image.queryByRole('alert')).toBeNull()
  expect(screen.getAllByRole('button', { name: '预算凭证' })).toHaveLength(1)
  expect(api.versions).toHaveLength(1)
  expect(api.actions).toHaveLength(0)
  expect(api.fetch.mock.calls.filter(([path]) => String(path).endsWith('/files'))).toHaveLength(2)
})
