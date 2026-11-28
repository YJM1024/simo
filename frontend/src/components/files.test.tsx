import '@testing-library/jest-dom/vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, expect, it, vi } from 'vitest'
import * as api from '../fileApi'
import type { Session } from '../types'
import { FileApprovals } from './FileApprovals'
import { FileRows, MobileFiles, SessionFiles, UploadButton } from './SessionFiles'
import { WorkbenchDeliverables } from './WorkbenchDeliverables'

vi.mock('../fileApi', async original => ({
  ...await original<typeof import('../fileApi')>(), readPreview:vi.fn(), listSessionFiles:vi.fn(), uploadFiles:vi.fn(),
  listUserDeliverables:vi.fn(), listFileApprovals:vi.fn(), decideFileApproval:vi.fn(),
}))
const session: Session = {id:'root',parentId:'',title:'文件',createdAt:1,pinned:false,archived:false}
const markdown = (s:string) => <article>{s}</article>
const entry=(name:string,mime='text/plain'): api.SessionFile=>({id:name,name,mime,size:1280,createdAt:1,kind:'upload',source:{},previewUrl:'/in/'+name,downloadUrl:'/out/'+name})
const button=(name:string)=>screen.getByRole('button',{name})
beforeEach(()=>{vi.clearAllMocks()})
it('validates the remaining attachment slots, resets the chooser, and recovers from a rejected upload',async()=>{
  const onBusy=vi.fn(), onUploaded=vi.fn()
  vi.mocked(api.uploadFiles).mockRejectedValueOnce(new Error('读取失败')).mockResolvedValueOnce([{id:'n',name:'a',mime:'text/plain'}])
  render(<UploadButton sessionId="s" label="选择" remaining={1} onBusy={onBusy} onUploaded={onUploaded}/>)
  const input=screen.getByLabelText('选择',{selector:'input'})
  const click=vi.spyOn(input,'click')
  fireEvent.click(button('选择'))
  expect(click).toHaveBeenCalledOnce()
  const file=new File(['a'],'a.txt')
  fireEvent.change(input,{target:{files:[]}})
  fireEvent.change(input,{target:{files:[file,file]}})
  expect(screen.getByRole('alert')).toHaveTextContent('最多 5')
  expect(api.uploadFiles).not.toHaveBeenCalled()
  fireEvent.change(input,{target:{files:[file]}})
  expect(await screen.findByRole('alert')).toHaveTextContent('读取失败')
  fireEvent.change(input,{target:{files:[file]}})
  await waitFor(()=>expect(onUploaded).toHaveBeenCalledWith([{id:'n',name:'a',mime:'text/plain'}]))
  expect(onBusy.mock.calls).toEqual([[true],[false],[true],[false]])
})
it('previews only the first 128 KB as safe plain text and supports a failed read followed by retry',async()=>{
  const text = 'a'.repeat(128*1024)+'END'
  vi.mocked(api.readPreview).mockRejectedValueOnce(new Error('已删除')).mockResolvedValueOnce(new Blob([text]))
  render(<FileRows files={[entry('代码.ts'),entry('合同.pdf','application/pdf'),entry('表.xlsx','application/zip')]} renderMarkdown={markdown}/>)
  fireEvent.click(button('预览 代码.ts'))
  expect(await screen.findByRole('alert')).toHaveTextContent('已删除')
  fireEvent.click(button('重试预览'))
  await screen.findByText('仅预览前 128 KB，完整内容可下载查看。')
  expect(document.querySelector('code')?.textContent).toBe('a'.repeat(128*1024))
  fireEvent.click(button('关闭预览'))
  expect(screen.queryByRole('region')).toBeNull()
  expect(screen.getByRole('link',{name:'预览 合同.pdf'})).toHaveAttribute('target','_blank')
  fireEvent.click(button('预览 表.xlsx'))
  expect(screen.getByText('此格式可下载后查看。')).toBeVisible()
})
it('revokes preview URLs after image errors and renders Markdown through the existing renderer',async()=>{
  const create=vi.spyOn(URL,'createObjectURL').mockReturnValue('blob:unit')
  const revoke=vi.spyOn(URL,'revokeObjectURL').mockImplementation(()=>{})
  vi.mocked(api.readPreview).mockResolvedValueOnce(new Blob(['img'])).mockResolvedValueOnce(new Blob(['# 标题']))
  try {
    render(<FileRows files={[entry('图.png','image/png'),entry('报告.md','text/markdown')]} renderMarkdown={markdown}/>)
    fireEvent.click(button('预览 图.png'))
    fireEvent.error(await screen.findByRole('img',{name:'图.png'}))
    expect(screen.getByRole('alert')).toHaveTextContent('图片无法显示')
    fireEvent.click(button('预览 报告.md'))
    expect(await screen.findByText('# 标题')).toBeVisible()
    expect(revoke).toHaveBeenCalledWith('blob:unit')
    fireEvent.click(button('预览 报告.md'))
    expect(screen.queryByText('# 标题')).toBeNull()
  } finally { create.mockRestore(); revoke.mockRestore() }
})
it('allows the active source to supersede old reads and offers a retry after a failed listing',async()=>{
  let release:(files:api.SessionFile[])=>void=()=>{}
  vi.mocked(api.listSessionFiles).mockImplementationOnce(()=>new Promise(resolve=>{release=resolve}))
    .mockRejectedValueOnce(new Error('网络不可用')).mockResolvedValueOnce([entry('最新')]).mockResolvedValueOnce([])
  render(<SessionFiles session={session} renderMarkdown={markdown}/>)
  expect(screen.getByRole('status')).toHaveTextContent('文件加载中')
  fireEvent.change(screen.getByRole('combobox'),{target:{value:'upload'}})
  expect(await screen.findByRole('alert')).toHaveTextContent('网络不可用')
  await act(async()=>{release([entry('过期')])})
  expect(screen.queryByText('过期')).toBeNull()
  fireEvent.click(button('重试'))
  expect(await screen.findByText('最新')).toBeVisible()
  fireEvent.click(button('刷新文件'))
  expect(await screen.findByText('暂无文件')).toBeVisible()
})
it('restores a list after upload, hides archived approval actions, and displays a draft explanation',async()=>{
  vi.mocked(api.listSessionFiles).mockResolvedValueOnce([]).mockResolvedValueOnce([entry('note')])
  vi.mocked(api.uploadFiles).mockResolvedValueOnce([{id:'a',name:'note',mime:'text/plain'}])
  const v=render(<SessionFiles session={session} renderMarkdown={markdown}/>)
  await screen.findByText('暂无文件')
  fireEvent.change(screen.getByLabelText('上传文件',{selector:'input'}),{target:{files:[new File(['a'],'note')]}})
  expect(await screen.findByText('note')).toBeVisible()
  expect(screen.getByRole('combobox')).toHaveValue('upload')
  v.rerender(<SessionFiles session={{...session,archived:1}} renderMarkdown={markdown}/>)
  expect(button('上传文件')).toBeDisabled()
  expect(screen.queryByRole('button',{name:'文件生成审批'})).toBeNull()
  v.rerender(<SessionFiles session={{...session,draft:true}} renderMarkdown={markdown}/>)
  expect(screen.getByText('发送第一条消息后可查看会话文件。')).toBeVisible()
})
it('lets mobile users open and dismiss their file dialog',async()=>{
  vi.mocked(api.listSessionFiles).mockResolvedValueOnce([])
  render(<MobileFiles session={session} renderMarkdown={markdown}/>)
  const modal=document.querySelector('dialog')!
  // jsdom has no native top layer; preserve the native open/close contract.
  modal.showModal=()=>modal.setAttribute('open','')
  modal.close=()=>{modal.removeAttribute('open');modal.dispatchEvent(new Event('close'))}
  fireEvent.click(button('文件'))
  expect(await screen.findByText('暂无文件')).toBeVisible()
  fireEvent.click(button('关闭文件'))
  expect(modal.open).toBe(false)
})
it('limits review actions to the selected request and retries load and decision errors',async()=>{
  const a={id:'a',tool:'make_pdf',status:'pending',args:'{"filename":"预算.pdf"}'}
  const b={...a,id:'b',tool:'make_image',args:'broken'}
  vi.mocked(api.listFileApprovals).mockRejectedValueOnce(new Error('未连接')).mockResolvedValueOnce([a,b]).mockResolvedValueOnce([b]).mockResolvedValueOnce([])
  vi.mocked(api.decideFileApproval).mockRejectedValueOnce(new Error('权限不足')).mockResolvedValueOnce(JSON.stringify({ok:true,artifact:{name:'预算.pdf'}})).mockResolvedValueOnce('')
  const onChanged=vi.fn()
  render(<FileApprovals sessionId="s" onChanged={onChanged}/>)
  fireEvent.click(button('文件生成审批'))
  expect(await screen.findByRole('alert')).toHaveTextContent('未连接')
  fireEvent.click(button('刷新审批'))
  const request=await screen.findByRole('article',{name:'生成 预算.pdf'})
  fireEvent.click(within(request).getByRole('button',{name:'允许本次生成'}))
  expect(await screen.findByRole('alert')).toHaveTextContent('权限不足')
  fireEvent.click(within(request).getByRole('button',{name:'允许本次生成'}))
  await screen.findByText('已生成 预算.pdf')
  fireEvent.click(within(await screen.findByRole('article',{name:'生成 图片'})).getByRole('button',{name:'拒绝生成'}))
  await screen.findByText('已拒绝本次生成')
  expect(await screen.findByText('本会话暂无待审批的文件。')).toBeVisible()
  expect(api.decideFileApproval).toHaveBeenLastCalledWith('s','b',false)
  expect(onChanged).toHaveBeenCalledTimes(2)
})
it('keeps prior workbench pages, deduplicates overlap, and maintains empty navigation',async()=>{
  vi.mocked(api.listUserDeliverables).mockResolvedValueOnce({deliverables:[entry('one')],hasMore:true,total:2})
    .mockRejectedValueOnce(new Error('没有权限')).mockResolvedValueOnce({deliverables:[entry('one'),entry('two')],hasMore:false,total:2})
    .mockResolvedValueOnce({deliverables:[],hasMore:false,total:0})
  const onChat=vi.fn()
  const v=render(<WorkbenchDeliverables onChat={onChat} renderMarkdown={markdown}/>)
  fireEvent.click(await screen.findByRole('button',{name:'加载更多交付物'}))
  await screen.findByText('没有权限')
  fireEvent.click(button('重试'))
  await screen.findByText('two')
  expect(screen.getAllByText('one')).toHaveLength(1)
  v.unmount()
  render(<WorkbenchDeliverables onChat={onChat} renderMarkdown={markdown}/>)
  fireEvent.click(await screen.findByRole('button',{name:'去对话'}))
  expect(onChat).toHaveBeenCalledOnce()
})

it.each(['reject','resolve'])('does not replace the active approval list after a %s from the old session',async terminal=>{
  let complete:(items:api.FileApproval[])=>void=()=>{}, fail:(e:Error)=>void=()=>{}
  vi.mocked(api.listFileApprovals).mockImplementationOnce(()=>new Promise((resolve,reject)=>{complete=resolve;fail=reject}))
    .mockResolvedValueOnce([{id:'a',tool:'make_docx',status:'pending',args:'{}'}])
  const v=render(<FileApprovals sessionId="old" onChanged={()=>{}}/>)
  fireEvent.click(button('文件生成审批'))
  v.rerender(<FileApprovals sessionId="new" onChanged={()=>{}}/>)
  await screen.findByRole('article',{name:'生成 Word'})
  await act(async()=>terminal==='resolve'?complete([]):fail(new Error('旧会话')))
  expect(screen.getByRole('article',{name:'生成 Word'})).toBeVisible()
  expect(screen.queryByRole('alert')).toBeNull()
})
it.each(['resolve','reject'])('ignores abandoned workbench requests that %s after unmount',async terminal=>{
  let complete:(page:{deliverables:api.BrowserFile[];hasMore:boolean;total:number})=>void=()=>{},fail:(e:Error)=>void=()=>{}
  vi.mocked(api.listUserDeliverables).mockImplementationOnce(()=>new Promise((resolve,reject)=>{complete=resolve;fail=reject}))
    .mockResolvedValueOnce({deliverables:[entry('当前页')],hasMore:false,total:1})
  const view=()=> <WorkbenchDeliverables onChat={()=>{}} renderMarkdown={markdown}/>
  const v=render(view());v.unmount()
  render(view())
  await screen.findByText('当前页')
  await act(async()=>terminal==='resolve'?complete({deliverables:[entry('旧页')],hasMore:false,total:1}):fail(new Error('旧会话')))
  expect(screen.queryByText('旧页')).toBeNull()
  expect(screen.queryByRole('alert')).toBeNull()
})
