import { createServer, type Server } from 'node:http'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryEntry } from './MemoryEntry'
import { dialogInJsdom, fixtureItem, memoryFixture } from '../../testing/memory-fixture'

let api: ReturnType<typeof memoryFixture>
let server: Server
const click = (name: string) => fireEvent.click(screen.getByRole('button', { name }))

// Exercise the complete rendered read/write path over HTTP, including JSON serialization,
// query escaping, status/error handling and revalidation after a maintenance operation.
beforeEach(async () => {
  dialogInJsdom()
  api = memoryFixture()
  server = createServer(async (req, res) => {
    const chunks = []
    for await (const chunk of req) chunks.push(chunk)
    const result = api.route(req.url!, req.method, Buffer.concat(chunks).toString())
    res.writeHead(result.code, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify(result.body))
  })
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', resolve)
  })
  const address = server.address()
  if (!address || typeof address === 'string') throw new Error('HTTP fixture has no TCP address')
  const nativeFetch = globalThis.fetch.bind(globalThis)
  vi.stubGlobal('fetch', (url: string, init?: RequestInit) =>
    nativeFetch(new URL(url, 'http://127.0.0.1:' + address.port), init))
  render(<MemoryEntry sessionId="会话/一" />)
  click('记忆')
})
afterEach(async () => {
  vi.unstubAllGlobals()
  server.closeAllConnections()
  await new Promise<void>(resolve => server.close(() => resolve()))
})

describe('记忆面板与 HTTP 接口', () => {
  it('从列表依次核对来源、关系、两条冲突记录与召回引用', async () => {
    expect(await screen.findByText(fixtureItem.content)).toBeVisible()
    expect(screen.getByText(/全局 · 用户 · 用户确认/)).toBeVisible()
    fireEvent.change(screen.getByLabelText('记忆作用域'), { target: { value:'global' } })
    fireEvent.change(screen.getByLabelText('记忆关键词'), { target: { value:'海棠' } })
    click('搜索')
    expect(await screen.findByText(fixtureItem.content)).toBeVisible()
    expect(api.calls.at(-1)).toMatchObject({path:'/api/memory/items?scope=global&q=%E6%B5%B7%E6%A3%A0',method:'GET'})
    click('实体与关系')
    expect(await screen.findByText('海棠 · 负责人 · 司墨')).toBeVisible()
    expect(await screen.findByText('海棠的预算摘要')).toBeVisible()
    fireEvent.change(screen.getByLabelText('摘要层级'), { target:{value:'4'} })
    fireEvent.change(screen.getByLabelText('摘要视角'), { target:{value:'what_is'} })
    expect(await screen.findByText('海棠的预算摘要')).toBeVisible()
    fireEvent.change(screen.getByLabelText('记忆实体'), { target:{value:'a1'} })
    expect(await screen.findByText('该实体暂无关系。')).toBeVisible()
    expect(await screen.findByText(/该实体在此视角/)).toBeVisible()
    click('争议')
    expect(await screen.findByText(fixtureItem.content)).toBeVisible()
    expect(screen.getByText('海棠预算采用美元')).toBeVisible()
    click('召回')
    fireEvent.change(screen.getByLabelText('召回问题'), {target:{value:'预算 ？'}})
    click('查询召回')
    expect(await screen.findByText(fixtureItem.content)).toBeVisible()
    expect(screen.getByText('来源 m-a@v2')).toBeVisible()
    expect(screen.getByRole('list',{name:'按分数排序的召回结果'})).toHaveTextContent('召回分数 0.9250')
    expect(screen.getByText('海棠 → 司墨')).toBeVisible()
    expect(screen.getByText('本次向量候选 3 条')).toBeVisible()
    expect(new URL(api.calls.at(-1)!.path, 'http://local').searchParams.get('sessionId')).toBe('会话/一')
    click('关闭记忆')
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('键盘提交搜索后保持输入焦点，异步结果更新不丢失键盘位置', async () => {
    const user = userEvent.setup()
    const search = await screen.findByRole('textbox', { name: '记忆关键词' })
    await user.type(search, '海棠{Enter}')
    expect(await screen.findByText(fixtureItem.content)).toBeVisible()
    expect(document.activeElement).toBe(search)
    expect(api.calls.at(-1)).toMatchObject({ path: '/api/memory/items?q=%E6%B5%B7%E6%A3%A0', method: 'GET' })
  })

  it('记忆对话框首末 Tab 与 Shift+Tab 均循环留在面板内', async () => {
    const dialog = screen.getByRole('dialog', { name: '记忆' })
    const close = screen.getByRole('button', { name: '关闭记忆' })
    const search = await screen.findByRole('textbox', { name: '记忆关键词' })
    const submit = screen.getByRole('button', { name: '搜索' })
    submit.focus()
    fireEvent.keyDown(dialog, { key: 'Tab' })
    expect(document.activeElement).toBe(close)
    close.focus()
    fireEvent.keyDown(dialog, { key: 'Tab', shiftKey: true })
    expect(document.activeElement).toBe(submit)
    expect(dialog.contains(document.activeElement)).toBe(true)
    expect(search).toBeInTheDocument()
  })

  it('维护操作拒绝、重试和成功刷新各自的数据', async () => {
    api.denied.add('maintenance')
    click('迁移与索引')
    expect(await screen.findByRole('alert')).toHaveTextContent('没有权限')
    api.denied.clear()
    click('重试')
    expect(await screen.findByText('尚无记录')).toBeVisible()
    api.denied.add('rebuild')
    click('重建记忆索引')
    expect(await screen.findByRole('alert')).toHaveTextContent('没有权限')
    api.denied.clear()
    click('重建记忆索引')
    expect(await screen.findByText('已重建索引 · 2 个实体 · 1 条关系 · 1 条向量')).toBeVisible()
    expect(await screen.findByText('已启用 · 1 条')).toBeVisible()
    click('向量与巩固')
    expect(await screen.findByText('本会话暂无巩固记录。')).toBeVisible()
    click('巩固本会话')
    expect(await screen.findByText('已处理 3 条记录')).toBeVisible()
    expect(screen.getByRole('status')).toHaveTextContent('巩固处理结果 · 已完成')
    expect(api.calls.filter(c=>c.path==='/api/maintenance/memory/consolidate')).toEqual([
      {path:'/api/maintenance/memory/consolidate',method:'POST',body:JSON.stringify({sessionId:'会话/一'})},
    ])
  })

  it('混合版本服务返回新型关系和任务状态时仍能读取，普通 HTTP 错误可恢复', async()=>{
    const route=api.route.bind(api)
    let unavailable=true
    vi.spyOn(api,'route').mockImplementation((url,method,body)=>{
      if (url.startsWith('/api/memory/maintenance') && unavailable) return {code:500,body:{}}
      if (url.startsWith('/api/memory/graph?')) return {code:200,body:{edges:[{from:'s1',to:'跨页实体',relType:'derived_from'}]}}
      if (url.startsWith('/api/memory/consolidation?')) return {code:200,body:{enabled:true,threshold:8,jobs:[
        {id:'new-type',status:'waiting_review',createdCount:0,mergedCount:0,conflictCount:0,reason:''}
      ]}}
      if (url.startsWith('/api/memory/recall?')) return {code:200,body:{mode:'R1',vectorEnabled:true,items:[],paths:[],warnings:['local_index_updating']}}
      return route(url,method,body)
    })
    click('迁移与索引')
    expect(await screen.findByRole('alert')).toHaveTextContent('500')
    api.empty.add('maintenance')
    unavailable=false
    click('重试')
    expect(await screen.findByText('已关闭 · 0 条')).toBeVisible()
    click('实体与关系')
    expect(await screen.findByText('海棠 · derived_from · 跨页实体')).toBeVisible()
    click('召回')
    fireEvent.change(screen.getByLabelText('召回问题'),{target:{value:'重建前'}})
    click('查询召回')
    expect(await screen.findByText('本次向量候选 0 条')).toBeVisible()
    expect(screen.getByText(/local_index_updating/)).toBeVisible()
    click('向量与巩固')
    expect(await screen.findByText('waiting_review')).toBeVisible()
  })

  it('服务返回空结果时明确指示作用域、冲突、实体和召回状态', async () => {
    for (const route of ['entities','items','conflicts','recall','consolidation']) api.empty.add(route)
    click('实体与关系')
    expect(await screen.findByText('暂无记忆实体。')).toBeVisible()
    click('争议')
    expect(await screen.findByText('暂无争议记录。')).toBeVisible()
    click('条目')
    expect(await screen.findByText(/暂无记忆条目/)).toBeVisible()
    fireEvent.change(screen.getByLabelText('记忆关键词'), {target:{value:'不存在'}})
    click('搜索')
    expect(await screen.findByText('没有匹配的记忆。')).toBeVisible()
    click('召回')
    fireEvent.change(screen.getByLabelText('召回问题'), {target:{value:'不存在'}})
    click('查询召回')
    expect(await screen.findByText('没有召回匹配记忆。')).toBeVisible()
    expect(screen.getByText(/未找到语义路径/)).toBeVisible()
    click('向量与巩固')
    expect(await screen.findByRole('button',{name:'巩固本会话'})).toBeDisabled()
  })
})
