import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ApiError } from '../api'
import { MemoryEntry } from './MemoryEntry'
import { errorMessage, memoryPath, MemoryRead } from './MemoryRead'
import { dialogInJsdom, fixtureItem, memoryFixture } from '../../testing/memory-fixture'

let api: ReturnType<typeof memoryFixture>
const click = (label: string) => fireEvent.click(screen.getByRole('button', { name: label }))
function open() {
  render(<MemoryEntry sessionId="会话一" />)
  click('记忆')
}
beforeEach(() => {
  dialogInJsdom()
  api = memoryFixture()
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    const response = api.route(url, init?.method, String(init?.body ?? ''))
    return Response.json(response.body, { status: response.code })
  }))
})
afterEach(() => vi.unstubAllGlobals())

describe('记忆浏览', () => {
  it('保留来源、时间、范围，筛选后显示真实空态，关窗回到原页面', async () => {
    open()
    expect(await screen.findByText(fixtureItem.content)).toBeVisible()
    expect(screen.getByText(/用户确认/)).toHaveTextContent('全局')
    expect(document.querySelector('time')).toHaveAttribute('datetime', new Date(fixtureItem.updatedAt).toISOString())
    fireEvent.change(screen.getByLabelText('记忆作用域'), { target: { value: 'global' } })
    fireEvent.change(screen.getByLabelText('记忆关键词'), { target: { value: ' Q & 百分号% ' } })
    click('搜索')
    expect(await screen.findByText('没有匹配的记忆。')).toBeVisible()
    expect(api.calls.at(-1)?.path).toBe('/api/memory/items?scope=global&q=Q+%26+%E7%99%BE%E5%88%86%E5%8F%B7%25')
    click('关闭记忆')
    expect(screen.queryByRole('dialog')).toBeNull()
    api.empty.add('items')
    click('记忆')
    expect(await screen.findByText(/暂无记忆条目/)).toBeVisible()
  })

  it('切换实体时不会把上一个实体摘要当成新实体结果', async () => {
    open()
    click('实体与关系')
    expect(await screen.findByText('海棠 · 负责人 · 司墨')).toBeVisible()
    expect(await screen.findByText('海棠的预算摘要')).toBeVisible()
    fireEvent.change(screen.getByLabelText('摘要视角'), { target: { value: 'how_to' } })
    fireEvent.change(screen.getByLabelText('摘要层级'), { target: { value: '3' } })
    fireEvent.change(screen.getByLabelText('记忆实体'), { target: { value: 'a1' } })
    expect(await screen.findByText('该实体暂无关系。')).toBeVisible()
    expect(await screen.findByText(/此视角和层级暂无摘要/)).toBeVisible()
    expect(screen.queryByText('海棠的预算摘要')).toBeNull()
    expect(api.calls.at(-1)?.path).toContain('entityId=a1&level=3&view=how_to')
    click('条目')
    api.empty.add('entities')
    click('实体与关系')
    expect(await screen.findByText('暂无记忆实体。')).toBeVisible()
  })

  it('同时呈现两版冲突记忆与理由，读权限被拒后可重试', async () => {
    open()
    api.denied.add('conflicts')
    click('争议')
    expect(await screen.findByRole('alert')).toHaveTextContent('没有权限')
    api.denied.clear()
    click('重试')
    expect(await screen.findByText('海棠预算采用美元')).toBeVisible()
    expect(screen.getByText(fixtureItem.content)).toBeVisible()
    expect(screen.getByText('币种不一致')).toBeVisible()
    api.empty.add('conflicts')
    click('条目')
    click('争议')
    expect(await screen.findByText('暂无争议记录。')).toBeVisible()
  })

  it('召回给出模式、引用、关联路径，并处理无命中与降级提示', async () => {
    open()
    click('召回')
    expect(screen.getByRole('button', { name: '查询召回' })).toBeDisabled()
    fireEvent.change(screen.getByLabelText('召回问题'), { target: { value: '预算' } })
    click('查询召回')
    expect(await screen.findByText('来源 m-a@v2')).toBeVisible()
    expect(screen.getByRole('list',{name:'按分数排序的召回结果'})).toHaveTextContent('召回分数 0.9250')
    expect(screen.getByText(/召回模式 R2/)).toHaveTextContent('已启用')
    expect(screen.getByText('海棠 → 司墨')).toBeVisible()
    expect(screen.getByText('本次向量候选 3 条')).toBeVisible()
    api.empty.add('recall')
    fireEvent.change(screen.getByLabelText('召回问题'), { target: { value: '未知' } })
    click('查询召回')
    expect(await screen.findByText('没有召回匹配记忆。')).toBeVisible()
    expect(screen.getByText(/未找到语义路径/)).toBeVisible()
  })

  it('巩固使用开启的会话且刷新真实任务结果，关闭自动巩固时禁用操作', async () => {
    open()
    click('向量与巩固')
    expect(await screen.findByText('本会话暂无巩固记录。')).toBeVisible()
    click('巩固本会话')
    expect(await screen.findByText('已处理 3 条记录')).toBeVisible()
    expect(screen.getByRole('status')).toHaveTextContent('已完成')
    expect(api.calls.find(c => c.method === 'POST')?.body).toBe(JSON.stringify({ sessionId: '会话一' }))
    click('条目')
    api.empty.add('consolidation')
    click('向量与巩固')
    expect(await screen.findByRole('button', { name: '巩固本会话' })).toBeDisabled()
  })

  it('索引读取失败不提供维护按钮，维护失败后保留真实结果并可恢复', async () => {
    open()
    api.denied.add('maintenance')
    click('迁移与索引')
    expect(await screen.findByRole('alert')).toHaveTextContent('没有权限')
    expect(screen.queryByRole('button', { name: '重建记忆索引' })).toBeNull()
    api.denied.clear()
    api.empty.add('maintenance')
    click('重试')
    expect(await screen.findByText('尚无记录')).toBeVisible()
    expect(screen.getByText('已关闭 · 0 条')).toBeVisible()
    api.denied.add('rebuild')
    click('重建记忆索引')
    expect(await screen.findByRole('alert')).toHaveTextContent('没有权限')
    api.denied.clear()
    api.empty.clear()
    click('重建记忆索引')
    expect(await screen.findByText(/已重建索引/)).toBeVisible()
    expect(await screen.findByText('已启用 · 1 条')).toBeVisible()
    expect(screen.queryByText('尚无记录')).toBeNull()
  })

  it('遇到较新服务的状态或未装载的实体仍保留标识，向量关闭数据不会伪造命中', async () => {
    const route=api.route.bind(api)
    vi.spyOn(api,'route').mockImplementation((url,method,body) => {
      if (url.includes('/graph?')) return {code:200,body:{edges:[{from:'s1',to:'pending-peer',relType:'new-relation'}]}}
      if (url.includes('/recall?')) return {code:200,body:{mode:'R2',vectorEnabled:true,items:[],paths:[],warnings:['future_reason']}}
      if (url.includes('/consolidation?')) return {code:200,body:{enabled:true,threshold:8,jobs:[
        {id:'p',status:'待外部输入',createdCount:0,mergedCount:0,conflictCount:0,reason:''},
      ]}}
      return route(url,method,body)
    })
    open()
    click('实体与关系')
    expect(await screen.findByText('海棠 · new-relation · pending-peer')).toBeVisible()
    click('召回')
    fireEvent.change(screen.getByLabelText('召回问题'), {target:{value:'索引前'}})
    click('查询召回')
    expect(await screen.findByText('本次向量候选 0 条')).toBeVisible()
    expect(screen.getByText(/future_reason/)).toBeVisible()
    click('向量与巩固')
    expect(await screen.findByText('待外部输入')).toBeVisible()
  })

  it('慢请求与取消请求不能覆盖已切换页面', async () => {
    let resolveFirst!: (response: Response) => void
    const first = new Promise<Response>(resolve => { resolveFirst = resolve })
    vi.mocked(fetch).mockImplementationOnce(() => first)
    const view = render(<MemoryRead<{ items: { content: string }[] }> path="/api/memory/old">{data => data.items[0].content}</MemoryRead>)
    expect(screen.getByText('正在读取记忆…')).toBeVisible()
    view.rerender(<MemoryRead<{ items: { content: string }[] }> path="/api/memory/items">{data => data.items[0].content}</MemoryRead>)
    expect(await screen.findByText(fixtureItem.content)).toBeVisible()
    await act(async () => { resolveFirst(Response.json({ items: [{ content: '过期数据' }] })); await first })
    await waitFor(() => expect(screen.queryByText('过期数据')).toBeNull())
  })

  it('读取 URL 和错误文案覆盖编码、一般故障和权限不足', () => {
    expect(memoryPath('items', {})).toBe('/api/memory/items')
    expect(errorMessage(new ApiError('denied',401))).toContain('没有权限')
    expect(errorMessage(new Error('连接中断'))).toBe('连接中断')
    expect(errorMessage(null)).toBe('读取记忆失败')
  })
})
