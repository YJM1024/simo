import { afterEach, describe, expect, it, vi } from 'vitest'
import { formatFileSize, listSessionFiles, listUserDeliverables, previewType, readPreview, uploadFiles } from './fileApi'

afterEach(() => vi.unstubAllGlobals())
describe('file metadata and HTTP contracts', () => {
  it.each([[0,'0 B'], [1023,'1023 B'], [1024, '1.0 KB'], [1536, '1.5 KB'], [2097152, '2.0 MB']])('formats %d bytes', (bytes, result) => {
    expect(formatFileSize(Number(bytes))).toBe(result)
  })
  it.each([
    ['application/pdf','thing','pdf'], ['application/octet-stream','a.PDF','pdf'], ['image/png','a','image'],
    ['text/markdown; charset=utf-8','a','markdown'], ['application/octet-stream','a.MD','markdown'],
    ['text/plain','a','text'], ['application/octet-stream','A.TS','text'], ['application/zip','book.xlsx','download'],
  ])('classifies %s %s', (mime,name,result) => expect(previewType({mime,name})).toBe(result))
  it('requests session filter and unfiltered list with an abort signal', async () => {
    const f = vi.fn(async () => Response.json({files:[{id:'f'}]}))
    vi.stubGlobal('fetch', f)
    const {signal} = new AbortController()
    expect(await listSessionFiles('a b', '', signal)).toEqual([{id:'f'}])
    await listSessionFiles('a b','upload',signal)
    expect(f.mock.calls).toEqual([['/api/sessions/a%20b/files',{signal}],['/api/sessions/a%20b/files?kind=upload',{signal}]])
  })
  it('sends selected files in one multipart request', async () => {
    const f = vi.fn(async (_path:string, _init:RequestInit) => Response.json({attachments:[{id:'att'}]}))
    vi.stubGlobal('fetch', f)
    const files = [new File(['one'],'1.txt'),new File(['two'],'2.txt')]
    expect(await uploadFiles('s 1',files)).toEqual([{id:'att'}])
    const [url, request] = f.mock.calls[0]
    expect(url).toBe('/api/uploads?sessionId=s%201')
    expect(request.method).toBe('POST')
    expect((request.body as FormData).getAll('file')).toEqual(files)
  })
  it('requests the actual preview and paged user deliverables', async () => {
    const {signal}=new AbortController()
    const f=vi.fn().mockResolvedValueOnce(new Response('sample')).mockResolvedValueOnce(Response.json({deliverables:[],total:0,hasMore:false}))
    vi.stubGlobal('fetch',f)
    expect(await (await readPreview('/preview',signal)).text()).toBe('sample')
    expect(await listUserDeliverables(5,signal)).toEqual({deliverables:[],total:0,hasMore:false})
    expect(f).toHaveBeenCalledWith('/api/deliverables?limit=5&offset=5',{signal})
  })
  it.each([[404,{error:'会话不存在'},'会话不存在'],[404,{error:{message:'产物不存在'}},'产物不存在'],[403,{},'没有访问文件的权限'],[500,undefined,'文件请求失败（500）']])('reports API errors %d',async(status,body,msg)=>{
    vi.stubGlobal('fetch',vi.fn(async()=>new Response(body ? JSON.stringify(body) : 'oops',{status:Number(status)})))
    await expect(readPreview('/file', new AbortController().signal)).rejects.toThrow(String(msg))
  })
  it('reports network failure and preserves cancellation', async () => {
    vi.stubGlobal('fetch',vi.fn(async()=>{throw new Error('interrupted')}))
    const controller = new AbortController()
    await expect(readPreview('/file',controller.signal)).rejects.toThrow('网络请求失败')
    controller.abort()
    await expect(readPreview('/file',controller.signal)).rejects.toThrow('interrupted')
  })
})

it('scopes file generation reviews and both decisions to one session', async () => {
  const { listFileApprovals, decideFileApproval } = await import('./fileApi')
  const pending = {id:'1',tool:'make_pdf',args:'{}',status:'pending'}
  const f=vi.fn().mockResolvedValueOnce(Response.json({approvals:[pending,{...pending,tool:'read'},{...pending,status:'approved'}]}))
    .mockResolvedValueOnce(Response.json({result:'done'})).mockResolvedValueOnce(Response.json({}))
  vi.stubGlobal('fetch',f)
  expect(await listFileApprovals('S 1',new AbortController().signal)).toEqual([pending])
  expect(await decideFileApproval('S 1','1',true)).toBe('done')
  expect(await decideFileApproval('S 1','2',false)).toBe('')
  expect(f.mock.calls.map(([url])=>url)).toEqual(['/api/approvals?sessionId=S%201','/api/approvals/1?sessionId=S%201','/api/approvals/2?sessionId=S%201'])
  expect(f.mock.calls.slice(1).map(([,opts])=>JSON.parse(opts.body).decision)).toEqual(['allow_once','deny'])
})
