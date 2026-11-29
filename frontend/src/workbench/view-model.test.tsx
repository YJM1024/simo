import { fireEvent, render, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { ViewBlockContent } from './ViewBlock'
import { blockNames, makeView, resolveArgs, rowsOf, sessionImage, type ViewBlock } from './view-model'

describe('P3 受控视图模型', () => {
  it('将字段/行/选择映射到动作参数，缺失引用拒绝提交', () => {
    expect(
      resolveArgs(
        { id: '$row.id', p: { numbers: ['$field.n', 4] }, text: '$selection' },
        { row: { id: 'r' }, field: { n: 2 }, selection: '是' }
      )
    ).toEqual({ id: 'r', p: { numbers: [2, 4] }, text: '是' })
    expect(() => resolveArgs({ x: '$field.missing' }, { field: {} })).toThrow('缺少动作所需的数据')
    expect(rowsOf({ items: ['a', false, { id: 1 }] })).toEqual([{ text: 'a' }, { text: false }, { id: 1 }])
  })
  it('选择同会话文件目录返回的图片，兼容产品和原始文件ID', () => {
    const file = {
      id: 'file-artifact-abc',
      mime: 'image/png',
      previewUrl: '/api/artifacts/abc/content?source=files',
    }
    expect(sessionImage('artifact:abc', [file])).toBe(file.previewUrl)
    expect(sessionImage('artifact:file-artifact-abc', [file])).toBe(file.previewUrl)
    expect(
      sessionImage('attachment:k', [
        { id: 'file-upload-k', mime: 'image/jpeg', previewUrl: '/api/uploads/k?preview=1' },
      ])
    ).toBe('/api/uploads/k?preview=1')
    expect(sessionImage('artifact:absent', [file])).toBeUndefined()
    expect(sessionImage('artifact:abc', [{ ...file, previewUrl: 'https://example.org/x' }])).toBeUndefined()
    expect(sessionImage('artifact:abc', [{ ...file, mime: 'text/html' }])).toBeUndefined()
  })
  it('生成13类块、唯一ID、同会话只读绑定和对话等价说明', () => {
    const view = makeView('s', '  进展  ', Object.keys(blockNames), '正文', '下一步', '甲,乙')
    expect(view.title).toBe('进展')
    expect(view.blocks).toHaveLength(13)
    expect(new Set(view.blocks.map((b) => b.type)).size).toBe(13)
    expect(view.layout.areas.map((a) => a.block)).toEqual(view.blocks.map((b) => b.id))
    expect(view.blocks.filter((b) => b.data).every((b) => b.data!.args?.sessionId === '$session')).toBe(true)
    expect(view.equivalence.chatPrompt).toContain('当前会话')
  })
})

function draw(block: ViewBlock, data?: unknown, status = 'ready') {
  const invoke = vi.fn()
  const result = render(
    <ViewBlockContent
      block={block}
      files={[]}
      binding={{ blockId: block.id, status, data }}
      invoke={invoke}
    />
  )
  return { ...result, invoke }
}
const send = { id: '提交', action: 'chat.send' }
describe('P3 声明式块的呈现和交互', () => {
  it('只显示读取错误，不显示伪造的静态值', () => {
    draw({ id: 't', type: 'text', props: { text: '伪缓存' }, data: { action: 'task.get' } }, null, 'denied')
    expect(screen.queryByText('伪缓存')).toBeNull()
    expect(screen.getByRole('status').textContent).toContain('无权')
  })
  it('Markdown 安全渲染且未知类型保持其余页面可读', () => {
    const { unmount } = draw({
      id: 'm',
      type: 'markdown',
      props: { markdown: '**重点**\n<script>literal</script>' },
    })
    expect(screen.getByText('重点').tagName).toBe('STRONG')
    expect(document.body.querySelector('script')).toBeNull()
    unmount()
    draw({ id: 'u', type: 'unknown' })
    expect(screen.getByText('此视图块暂不支持。')).toBeTruthy()
  })
  it('表单保留字段的数值和布尔类型，按表单绑定提交', () => {
    const { invoke } = draw({
      id: 'f',
      type: 'form',
      props: {
        fields: [
          { id: 'name', label: '名称', type: 'textarea' },
          { id: 'n', label: '数量', type: 'number' },
          { id: 'ok', label: '接受', type: 'checkbox' },
          { id: 's', label: '范围', type: 'select', options: ['会话', '全部'] },
        ],
      },
      actions: [send],
    })
    fireEvent.change(screen.getByLabelText('名称'), { target: { value: '记录' } })
    fireEvent.change(screen.getByLabelText('数量'), { target: { value: '3' } })
    fireEvent.click(screen.getByLabelText('接受'))
    fireEvent.change(screen.getByLabelText('范围'), { target: { value: '会话' } })
    fireEvent.click(screen.getByRole('button', { name: '提交' }))
    expect(invoke.mock.calls[0][1].field).toEqual({ name: '记录', n: 3, ok: true, s: '会话' })
  })
  it('澄清选项和自定义回答都使用同一声明的动作', () => {
    const { invoke } = draw({
      id: 'q',
      type: 'ask',
      props: { question: '现在继续？', options: ['是', '否'], allowCustom: true },
      actions: [send],
    })
    fireEvent.click(screen.getByRole('button', { name: '是' }))
    expect(invoke).toHaveBeenCalledWith(send, { selection: '是', field: { answer: '是' } })
    fireEvent.change(screen.getByLabelText('其他回答'), { target: { value: '一小时后' } })
    fireEvent.click(screen.getByRole('button', { name: '提交回答' }))
    expect(invoke).toHaveBeenLastCalledWith(send, { selection: '一小时后', field: { answer: '一小时后' } })
  })
  it('排序、翻页按当前页的行调用动作', () => {
    const { invoke } = draw(
      {
        id: 'table',
        type: 'table',
        props: { columns: [{ key: 'title', label: '名称' }], pageSize: 1, sortable: true },
        actions: [send],
      },
      [
        { id: 'b', title: 'B' },
        { id: 'a', title: 'A' },
      ]
    )
    fireEvent.click(screen.getByRole('button', { name: '名称' }))
    expect(screen.getByRole('cell', { name: 'A' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '下一页' }))
    fireEvent.click(screen.getByRole('button', { name: '提交' }))
    expect(invoke.mock.calls[0][1].row.id).toBe('b')
  })
  it('看板按真实状态分组，未列出的状态也显示', () => {
    draw({ id: 'k', type: 'kanban', props: { columns: ['done'] } }, [
      { id: 'a', title: '归档预算', status: 'done' },
      { id: 'b', title: '另一事务', status: 'blocked' },
    ])
    const section = screen.getByRole('heading', { name: '已完成' }).parentElement!
    expect(within(section).getByText('归档预算')).toBeTruthy()
    expect(screen.getByRole('heading', { name: '阻塞' })).toBeTruthy()
  })
  it.each([
    ['text', { text: '说明' }, null, '说明'],
    ['image', { alt: '封面' }, null, '封面 · 无可用图片'],
    ['chat', {}, [{ id: 'm', sender: '用户', text: '进展' }], '用户 进展'],
    ['deliverable', {}, [{ id: 'a', name: '回执.pdf' }], '回执.pdf'],
    ['timeline', {}, [{ type: '任务完成', at: 123 }], '任务完成 123'],
    ['dag', {}, [{ id: 'a', title: '核对', dependsOn: ['t1'] }], '依赖 t1'],
  ] as const)('%s 在页面展示可见内容', (type, props, data, out) => {
    const { container } = draw({ id: 'b', type, props }, data)
    expect(container.textContent).toContain(out)
  })
  it('区分无进度和真实零，动作按钮由声明驱动', () => {
    const a = draw({ id: 'p', type: 'progress' }, {})
    expect(screen.getByText('暂无进度')).toBeTruthy()
    a.unmount()
    const b = draw({ id: 'p', type: 'progress' }, { progress: 0 })
    expect(screen.getByRole('progressbar').getAttribute('value')).toBe('0')
    b.unmount()
    const c = draw({ id: 'a', type: 'action', props: { label: '查看' }, actions: [send] })
    fireEvent.click(screen.getByRole('button', { name: '查看' }))
    expect(c.invoke).toHaveBeenCalledWith(send)
  })
})

it('保存与读取视图时保留服务端拒绝原因，网络异常不显示成功', async () => {
  const { executeViewAction, viewRequest, valueText, rowsOf } = await import('./view-model')
  const fetch = vi.spyOn(globalThis, 'fetch')
  try {
    fetch.mockResolvedValueOnce(new Response(JSON.stringify({ ok: true, data: { version: 1 } })))
    expect(
      (await executeViewAction('child', 'ui.set_view', { sessionId: 'else', reason: '保存' })).data
    ).toEqual({ version: 1 })
    const body = JSON.parse(String(fetch.mock.calls[0][1]?.body))
    expect(body.sessionId).toBe('child')
    fetch.mockResolvedValueOnce(new Response('{}', { status: 403 }))
    await expect(viewRequest('/views')).rejects.toThrow('没有权限')
    fetch.mockResolvedValueOnce(new Response(JSON.stringify({ error: '目标版本不存在' }), { status: 404 }))
    await expect(viewRequest('/views')).rejects.toThrow('目标版本不存在')
    fetch.mockResolvedValueOnce(new Response('offline', { status: 503 }))
    await expect(viewRequest('/views')).rejects.toThrow('503')
    fetch.mockResolvedValueOnce(new Response('{"ok":false,"error":{"message":"版本已过期"}}'))
    await expect(viewRequest('/views')).rejects.toThrow('版本已过期')
    expect(rowsOf(null)).toEqual([])
    expect(valueText([{ a: 1 }, false, 'b'])).toBe('false、b')
  } finally {
    fetch.mockRestore()
  }
})
