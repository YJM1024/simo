import { afterEach, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { SettingsAndSystem, ToolsCapabilities } from './SystemConsole'

const api = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../api', () => ({ request: api.request }))
afterEach(() => { cleanup(); localStorage.clear(); vi.restoreAllMocks(); vi.unstubAllGlobals() })

const model = {mode:'mock',provider:'mock',name:'integration-model',maxOutputTokens:2048,credentialConfigured:false,editable:true,modeEditable:true,nameEditable:true,restartRequired:false}
const info = {version:'5.0.0',os:'darwin',arch:'arm64',listenAddress:'127.0.0.1:8787',localOnly:true,dataDirectory:'/tmp/simo',databasePath:'/tmp/simo/simo.db',backupDirectory:'/tmp/simo/backups'}

it('fails closed on an empty model response, then retries and reads the real editable configuration', async () => {
  let modelReads = 0
  api.request.mockImplementation(async (path: string) => {
    if (path === '/api/settings/model') return ++modelReads === 1 ? {} : { model }
    if (path === '/api/system/info') return info
    if (path === '/api/system/backups') return { backups: [] }
    if (path === '/api/permissions?sessionId=main') return { sandbox: 'read-only', approval: 'ask' }
    if (path === '/api/health') return { ready: true }
    if (path === '/api/runtime/status') return { uptimeMs: 1, activeTasks: 0 }
    if (path.startsWith('/api/system/audit')) return { events: [], nextBefore: 0 }
    if (path === '/api/system/logs?limit=50') return { entries: [] }
    if (path === '/api/system/package') return { package: { version: '5.0.0', os: 'darwin', arch: 'arm64', available: false } }
    throw new Error(`unexpected API request ${path}`)
  })
  render(<SettingsAndSystem />)
  const errorMessage = await screen.findByText('服务未返回有效模型配置；请刷新重试')
  const failed = errorMessage.closest('[role="alert"]') as HTMLElement
  expect(within(document.querySelector('.model-active') as HTMLElement).getAllByText('读取失败').length).toBe(3)
  expect(screen.getByRole('button', { name: '保存模型设置' })).toBeDisabled()
  fireEvent.click(within(failed).getByRole('button', { name: '重试' }))
  expect(await screen.findByText('mock / integration-model')).toBeVisible()
  expect(screen.getByRole('button', { name: '保存模型设置' })).toBeEnabled()
  expect(modelReads).toBe(2)
})

it('integrates settings, preferences, and validated backup recovery with the local API', async () => {
  const calls:string[]=[]
  let pendingRestore=false
  let auditReads=0
  api.request.mockImplementation(async(path:string,init?:RequestInit)=>{
    calls.push(`${init?.method??'GET'} ${path}`)
    if(path==='/api/settings/model') return {model}
    if(path.startsWith('/api/permissions?sessionId=')) return {sandbox:'read-only',approval:'ask'}
    if(path==='/api/system/info') return info
    if(path==='/api/health') return {ready:true}
    if(path==='/api/runtime/status') return {uptimeMs:1000,activeTasks:1,recovering:false}
    if(path.startsWith('/api/system/audit')){if(path.includes('before='))return {events:[{id:1,type:'tool.call',at:1800000000000,tool:'web_fetch',result:'allow_once'}],nextBefore:0};if(++auditReads===2)throw new Error('audit temporarily unavailable');return {events:[{id:2,type:'settings.read',at:1800000000000,action:'model'}],nextBefore:2}}
    if(path==='/api/system/logs?limit=50') return {entries:[{id:1,at:1800000000000,level:'info',message:'ready'}],nextBefore:0}
    if(path==='/api/system/package') return {package:{version:'5.0.0',os:'darwin',arch:'arm64',available:false,reason:'operator package unavailable'}}
    if(path==='/api/system/backups'&&init?.method==='POST') return {backup:{id:'manual-a',kind:'manual',available:true}}
    if(path==='/api/system/backups/manual-a/restore'){pendingRestore=true;return {pending:{id:'manual-a',kind:'manual'},restartRequired:true}}
    if(path==='/api/system/backups/pending'&&init?.method==='DELETE'){pendingRestore=false;return {ok:true}}
    if(path==='/api/system/backups') return {backups:[{id:'manual-a',kind:'manual',createdAt:1800000000000,size:1024,available:true}],pending:pendingRestore?{id:'manual-a',kind:'manual'}:null}
    if(path==='/api/permissions'&&init?.method==='POST') return {sandbox:'workspace-write',approval:'ask'}
    throw new Error(`unexpected API request ${init?.method??'GET'} ${path}`)
  })
  // Keep the HTTP response mock separate from the jsdom Blob implementation: Node 22's
  // undici Response expects Blob.stream(), which jsdom's Blob does not implement.
  vi.stubGlobal('fetch',vi.fn(async()=>({ok:true,status:200,blob:async()=>new Blob(['backup'])})))
  vi.stubGlobal('URL',Object.assign(URL,{createObjectURL:vi.fn(()=> 'blob:backup'),revokeObjectURL:vi.fn()}))
  vi.spyOn(HTMLAnchorElement.prototype,'click').mockImplementation(()=>{})
  render(<SettingsAndSystem />)
  expect(await screen.findByText('mock / integration-model')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('作用会话'),{target:{value:'review'}})
  fireEvent.blur(screen.getByLabelText('作用会话'))
  await waitFor(()=>expect(calls).toContain('GET /api/permissions?sessionId=review'))
  fireEvent.change(screen.getByLabelText('文件与命令沙盒'),{target:{value:'workspace-write'}})
  await waitFor(()=>expect(calls).toContain('POST /api/permissions'))
  fireEvent.click(screen.getByRole('button',{name:'外观与快捷键'}))
  fireEvent.change(screen.getByLabelText('主题'),{target:{value:'dark'}})
  expect(document.documentElement.dataset.theme).toBe('dark')
  fireEvent.click(screen.getByRole('button',{name:'数据与能力'}))
  fireEvent.click(screen.getByRole('button',{name:'立即备份'}))
  await screen.findByText('备份已创建')
  fireEvent.click(await screen.findByRole('button',{name:'下载'}))
  await screen.findByText('备份文件已下载')
  fireEvent.change(screen.getByLabelText('导入备份'),{target:{files:[new File(['backup'],'manual.zip',{type:'application/zip'})]}})
  await screen.findByText('备份已导入')
  fireEvent.click(await screen.findByRole('button',{name:'恢复'}))
  fireEvent.click(screen.getByRole('button',{name:'确认暂存恢复'}))
  await screen.findByText(/恢复已暂存/)
  expect(calls).toContain('POST /api/system/backups/manual-a/restore')
  fireEvent.click(screen.getByRole('button',{name:'取消暂存'}))
  await screen.findByText('已取消暂存恢复')
  expect(calls).toContain('DELETE /api/system/backups/pending')
})

it('keeps the loaded permission selectable during keyboard focus changes and reloads only a changed session scope', async () => {
  const user=userEvent.setup()
  const permissionReads:string[]=[]
  api.request.mockImplementation(async(path:string,init?:RequestInit)=>{
    if(path==='/api/settings/model')return {model}
    if(path==='/api/system/info')return info
    if(path==='/api/system/backups')return {backups:[]}
    if(path==='/api/health')return {ready:true}
    if(path==='/api/runtime/status')return {uptimeMs:1,activeTasks:0}
    if(path.startsWith('/api/system/audit'))return {events:[],nextBefore:0}
    if(path==='/api/system/logs?limit=50')return {entries:[],nextBefore:0}
    if(path==='/api/system/package')return {package:{version:'5.0.0',os:'darwin',arch:'arm64',available:false}}
    if(path.startsWith('/api/permissions?sessionId=')){
      permissionReads.push(`GET ${path}`)
      return {sandbox:path.endsWith('review')?'workspace-write':'read-only',approval:'ask'}
    }
    throw new Error(`unexpected API request ${init?.method??'GET'} ${path}`)
  })
  render(<SettingsAndSystem />)
  await screen.findByText('mock / integration-model')
  const scope=screen.getByLabelText('作用会话')
  const sandbox=screen.getByLabelText('文件与命令沙盒')
  await waitFor(()=>expect(sandbox).toBeEnabled())
  expect(permissionReads).toEqual(['GET /api/permissions?sessionId=main'])
  scope.focus()
  await user.tab()
  expect(document.activeElement).toBe(sandbox)
  expect(sandbox).toBeEnabled()
  expect(sandbox).toHaveValue('read-only')
  expect(permissionReads).toEqual(['GET /api/permissions?sessionId=main'])
  fireEvent.change(scope,{target:{value:'review'}})
  scope.focus()
  await user.tab()
  await waitFor(()=>expect(sandbox).toBeEnabled())
  expect(sandbox).toHaveValue('workspace-write')
  expect(permissionReads).toEqual(['GET /api/permissions?sessionId=main','GET /api/permissions?sessionId=review'])
})

it('confirms a dangerous permission transition and reads the persisted full-access policy back', async () => {
  let sandbox='workspace-write'
  const calls:string[]=[]
  api.request.mockImplementation(async(path:string,init?:RequestInit)=>{
    calls.push(`${init?.method??'GET'} ${path}`)
    if(path==='/api/settings/model')return {model}
    if(path==='/api/permissions?sessionId=main')return {sandbox,approval:'ask'}
    if(path==='/api/system/info')return info
    if(path==='/api/health')return {ready:true}
    if(path==='/api/runtime/status')return {uptimeMs:1,activeTasks:0}
    if(path.startsWith('/api/system/audit'))return {events:[],nextBefore:0}
    if(path==='/api/system/backups')return {backups:[]}
    if(path==='/api/permissions'&&init?.method==='POST'){
      const body=JSON.parse(String(init.body))
      expect(body.confirm).toBe(true)
      sandbox=body.sandbox
      return {sandbox,approval:'ask'}
    }
    throw new Error(`unexpected API request ${init?.method??'GET'} ${path}`)
  })
  vi.spyOn(window,'confirm').mockReturnValue(true)
  render(<SettingsAndSystem />)
  await screen.findByText('mock / integration-model')
  fireEvent.change(screen.getByLabelText('文件与命令沙盒'),{target:{value:'danger-full-access'}})
  await screen.findByText('权限策略已保存')
  expect(window.confirm).toHaveBeenCalled()
  expect(calls).toContain('POST /api/permissions')
  expect(sandbox).toBe('danger-full-access')
  expect(screen.getByLabelText('文件与命令沙盒')).toHaveValue('danger-full-access')
})

it('integrates MCP checks, capability detail, one-time approval, execution result, and audit readback', async () => {
  let pending=false
  let mcpEnabled=false,mcpAvailable=false
  const calls:string[]=[]
  api.request.mockImplementation(async(path:string,init?:RequestInit)=>{
    calls.push(`${init?.method??'GET'} ${path}`)
    if(path==='/api/capabilities') return {capabilities:[{id:'mcp.echo.echo',name:'echo',description:'Echo the supplied text',kind:'mcp',level:'L2',enabled:true,available:true}],categories:[{id:'root',name:'能力根目录',level:'L0',available:true}]}
    if(path.startsWith('/api/approvals')&&init?.method==='POST'){pending=false;return {status:'approved',result:'echo:integration-pass'}}
    if(path.startsWith('/api/approvals')) return {approvals:pending?[{id:'approval-i',tool:'mcp.echo.echo',args:'{"message":"integration-pass"}',status:'pending',risk:'R2',sandbox:'workspace-write',createdAt:1,expiresAt:0}]:[]}
    if(path==='/api/capabilities/mcp') return {servers:[{id:'echo',name:'Integration echo',transport:'stdio',enabled:mcpEnabled,available:mcpAvailable,toolCount:mcpAvailable?1:0}]}
    if(path==='/api/capabilities/mcp/echo/check'){mcpAvailable=true;return {server:{id:'echo',name:'Integration echo',transport:'stdio',enabled:mcpEnabled,available:true,toolCount:1}}}
    if(path==='/api/capabilities/mcp/echo'&&init?.method==='PUT'){mcpEnabled=JSON.parse(String(init.body)).enabled;return {server:{id:'echo',name:'Integration echo',transport:'stdio',enabled:mcpEnabled,available:true,toolCount:1}}}
    if(path==='/api/capabilities/mcp.echo.echo') return {capability:{id:'mcp.echo.echo',name:'echo',description:'Echo the supplied text',kind:'mcp',level:'L2',enabled:true,available:true,schema:{type:'object',required:['message']},source:'trusted-local',scope:'global',risk:'R2',version:'1.0.0'}}
    if(path==='/api/capabilities/mcp.echo.echo/run'){pending=true;return {approvalId:'approval-i'}}
    throw new Error(`unexpected API request ${init?.method??'GET'} ${path}`)
  })
  render(<ToolsCapabilities />)
  expect(await screen.findByText('echo')).toBeTruthy()
  fireEvent.click(screen.getByRole('button',{name:'详情'}))
  expect(await screen.findByRole('dialog')).toHaveTextContent('参数结构')
  fireEvent.click(screen.getByRole('button',{name:'关闭'}))
  fireEvent.click(screen.getByRole('button',{name:'检查连接'}))
  await screen.findByText('连接检查已完成')
  fireEvent.click(screen.getByRole('button',{name:'Integration echo启用'}))
  await waitFor(()=>expect(calls).toContain('PUT /api/capabilities/mcp/echo'))
  fireEvent.click(screen.getByRole('button',{name:'运行'}))
  fireEvent.change(screen.getByLabelText('参数（JSON 对象）'),{target:{value:'{"message":"integration-pass"}'}})
  fireEvent.click(screen.getByRole('button',{name:'提交执行'}))
  await screen.findByText('操作已提交审批')
  fireEvent.click(await screen.findByRole('button',{name:'仅本次允许'}))
  expect(await screen.findByText('echo:integration-pass')).toBeTruthy()
  expect(calls).toContain('POST /api/approvals/approval-i?sessionId=main')
})

it('treats HTTP-200 web tool errors as failures, redacts URL secrets, and allows a later retry', async () => {
  let attempts = 0
  const web = { id: 'web_fetch', name: '联网抓取', description: '读取公开网页', kind: 'web', level: 'L2', enabled: true, available: true }
  api.request.mockImplementation(async (path: string, init?: RequestInit) => {
    if (path === '/api/capabilities') return { capabilities: [web], categories: [] }
    if (path.startsWith('/api/approvals')) return { approvals: [] }
    if (path === '/api/capabilities/mcp') return { servers: [] }
    if (path === '/api/capabilities/web_fetch/run' && init?.method === 'POST') {
      attempts++
      return attempts === 1
        ? { result: 'Error: 抓取失败: Get "https://operator:password@iana.org/domains/example?token=secret#private": TLS handshake timeout (code=network_error)' }
        : { result: '{"ok":true,"status":200,"url":"https://iana.org/domains/example?source=public","text":"Example page"}' }
    }
    throw new Error(`unexpected API request ${init?.method ?? 'GET'} ${path}`)
  })
  render(<ToolsCapabilities />)
  const row = (await screen.findByText('联网抓取')).closest('.capability-row') as HTMLElement
  fireEvent.click(within(row).getByRole('button', { name: '运行' }))
  fireEvent.click(screen.getByRole('button', { name: '提交执行' }))
  const alert = await screen.findByRole('alert')
  expect(alert).toHaveTextContent('工具执行失败')
  expect(alert).toHaveTextContent('TLS handshake timeout')
  expect(alert).not.toHaveTextContent('password')
  expect(alert).not.toHaveTextContent('secret')
  const failedResult = document.querySelector('.result-card pre')
  expect(failedResult).toBeTruthy()
  expect(failedResult?.textContent).toMatch(/https:\/\/iana\.org\/domains\/example/)
  expect(document.body.textContent).not.toMatch(/password|secret|private/)
  expect(screen.queryByText('能力已执行')).toBeNull()

  fireEvent.click(screen.getByRole('button', { name: '提交执行' }))
  expect(await screen.findByText('能力已执行', { selector: '[role="status"]' })).toBeVisible()
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.getByText(/source=public/)).toBeVisible()
  expect(attempts).toBe(2)
})

it('does not report an approved-but-failed tool operation as completed', async () => {
  let pending = true
  api.request.mockImplementation(async (path: string, init?: RequestInit) => {
    if (path === '/api/capabilities') return { capabilities: [], categories: [] }
    if (path.startsWith('/api/approvals') && init?.method === 'POST') {
      pending = false
      return { result: 'Error: 上游返回 HTTP 503 (code=upstream_error)' }
    }
    if (path.startsWith('/api/approvals')) return { approvals: pending ? [{ id: 'approval-web', tool: 'web_fetch', args: '{"url":"https://iana.org/"}', status: 'pending', risk: 'R1', createdAt: 1, expiresAt: 0 }] : [] }
    if (path === '/api/capabilities/mcp') return { servers: [] }
    throw new Error(`unexpected API request ${init?.method ?? 'GET'} ${path}`)
  })
  render(<ToolsCapabilities />)
  await screen.findByText('web_fetch')
  fireEvent.click(screen.getByRole('button', { name: '仅本次允许' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('工具执行失败')
  expect(screen.getByRole('alert')).toHaveTextContent('HTTP 503')
  expect(screen.queryByText('审批通过，操作已完成')).toBeNull()
  expect(await screen.findByText('当前会话没有待处理审批。')).toBeVisible()
})

it('searches and pages real capability results, persists a toggle, and validates operator run arguments', async () => {
  const calls:string[]=[]
  let enabled=false
  const first={id:'actions_describe',name:'Describe actions',description:'Inspect registered actions',kind:'native',level:'L2',enabled,available:true}
  const second={id:'web_search',name:'Public search',description:'Search public pages',kind:'web',level:'L2',enabled:true,available:true}
  api.request.mockImplementation(async(path:string,init?:RequestInit)=>{
    calls.push(`${init?.method??'GET'} ${path}`)
    if(path==='/api/capabilities'||path==='/api/capabilities?q=actions_describe')return {capabilities:[first],categories:[{id:'root',name:'能力根目录',level:'L0',available:true}],nextCursor:'cursor-actions'}
    if(path==='/api/capabilities?cursor=cursor-actions&q=actions_describe')return {capabilities:[second],categories:[{id:'web',name:'网络',level:'L1',available:true}],nextCursor:''}
    if(path==='/api/approvals?sessionId=main')return {approvals:[]}
    if(path==='/api/capabilities/mcp')return {servers:[]}
    if(path==='/api/capabilities/actions_describe'&&init?.method==='PUT'){enabled=JSON.parse(String(init.body)).enabled;return {capability:{...first,enabled}}}
    if(path==='/api/capabilities/actions_describe')return {capability:{...first,enabled}}
    throw new Error(`unexpected API request ${init?.method??'GET'} ${path}`)
  })
  render(<ToolsCapabilities />)
  await screen.findByText('Describe actions')
  fireEvent.change(screen.getByLabelText('搜索能力'),{target:{value:'actions_describe'}})
  fireEvent.click(screen.getByRole('button',{name:'搜索'}))
  await waitFor(()=>expect(calls).toContain('GET /api/capabilities?q=actions_describe'))
  fireEvent.click(await screen.findByRole('button',{name:'加载更多能力'}))
  await screen.findByText('Public search')
  expect(calls).toContain('GET /api/capabilities?cursor=cursor-actions&q=actions_describe')
  fireEvent.click(screen.getByRole('button',{name:'native'}))
  const capability=screen.getByText('Describe actions').closest('.capability-row') as HTMLElement
  fireEvent.click(within(capability).getByRole('button',{name:'Describe actions启用'}))
  await screen.findByText('Describe actions 已启用')
  expect(enabled).toBe(true)
  expect(screen.getByRole('button',{name:'Describe actions停用'})).toHaveAttribute('aria-pressed','true')
  fireEvent.click(within(capability).getByRole('button',{name:'详情'}))
  expect(await screen.findByText('服务端没有为此能力提供额外详情。')).toBeVisible()
  fireEvent.click(screen.getByRole('button',{name:'关闭'}))
  fireEvent.click(within(capability).getByRole('button',{name:'运行'}))
  fireEvent.change(screen.getByLabelText('参数（JSON 对象）'),{target:{value:'not-json'}})
  fireEvent.click(screen.getByRole('button',{name:'提交执行'}))
  expect(await screen.findByRole('alert')).toHaveTextContent('参数必须是合法 JSON 对象')
  fireEvent.click(screen.getByRole('button',{name:'取消'}))
})

it('clears stale approvals while refreshing, refuses to show them after a denied read, and recovers by retry', async () => {
  let failApprovals = false
  let emptyApprovals = false
  api.request.mockImplementation(async (path:string) => {
    if(path==='/api/capabilities')return {capabilities:[],categories:[]}
    if(path==='/api/approvals?sessionId=main') {
      if(failApprovals) throw new Error('403 forbidden')
      return {approvals: emptyApprovals ? [] : [{id:'real-approval',tool:'safe.read',args:'{}',status:'pending',risk:'R1',sandbox:'read-only'}]}
    }
    if(path==='/api/capabilities/mcp')return {servers:[]}
    throw new Error(`unexpected API request ${path}`)
  })
  render(<ToolsCapabilities />)
  expect(await screen.findByText('safe.read')).toBeVisible()
  failApprovals=true
  fireEvent.click(screen.getByRole('button',{name:/^刷新$/}))
  expect(await screen.findByRole('alert')).toHaveTextContent('403 forbidden')
  expect(await screen.findByText('审批列表不可用；刷新后重试。')).toBeVisible()
  expect(document.querySelector('.approval-card')).toBeNull()
  expect(screen.queryByRole('button',{name:'仅本次允许'})).toBeNull()
  failApprovals=false
  emptyApprovals=true
  fireEvent.click(screen.getByRole('button',{name:/^刷新$/}))
  expect(await screen.findByText('当前会话没有待处理审批。')).toBeVisible()
})

it('localizes capability controls, approval feedback and retry state while keeping identifiers intact', async () => {
  localStorage.setItem('simo.preferences', JSON.stringify({theme:'light',language:'en-US'}))
  api.request.mockImplementation(async (path:string) => {
    if(path==='/api/capabilities')return {capabilities:[{id:'actions_describe',name:'Describe actions',description:'Inspect registered actions',kind:'native',level:'L2',enabled:true,available:true}],categories:[]}
    if(path==='/api/approvals?sessionId=main')return {approvals:[]}
    if(path==='/api/capabilities/mcp')return {servers:[]}
    if(path==='/api/capabilities/actions_describe')return {capability:{id:'actions_describe',name:'Describe actions',description:'Inspect registered actions',kind:'native',level:'L2',enabled:true,available:true}}
    if(path==='/api/capabilities/actions_describe/run')return {result:'Registered actions: read and search'}
    throw new Error(`unexpected API request ${path}`)
  })
  render(<ToolsCapabilities />)
  expect(await screen.findByRole('heading',{name:'Capabilities'})).toBeVisible()
  expect(screen.getByRole('button',{name:'Refresh catalog'})).toBeVisible()
  const row=screen.getByText('Describe actions').closest('.capability-row') as HTMLElement
  fireEvent.click(within(row).getByRole('button',{name:'Run'}))
  expect(screen.getByLabelText('Arguments (JSON object)')).toBeVisible()
  fireEvent.change(screen.getByLabelText('Arguments (JSON object)'),{target:{value:'[]'}})
  fireEvent.click(screen.getByRole('button',{name:'Run capability'}))
  expect(await screen.findByRole('alert')).toHaveTextContent('Arguments must be a JSON object.')
  expect(screen.getByRole('button',{name:'Retry'})).toBeVisible()
})

it('treats empty system info and permission responses as unknown, locks stale permissions, and recovers on retry', async () => {
  let infoValue:Record<string,unknown>={}
  let permissionState:'empty'|'forbidden'|'valid'='empty'
  api.request.mockImplementation(async(path:string) => {
    if(path==='/api/settings/model')return {model}
    if(path==='/api/permissions?sessionId=main') {
      if(permissionState==='forbidden')throw new Error('403 forbidden')
      if(permissionState==='empty')return {}
      return {sandbox:'read-only',approval:'ask'}
    }
    if(path==='/api/system/info')return infoValue
    if(path==='/api/system/audit?limit=50')return {events:[],nextBefore:0}
    if(path==='/api/system/backups')return {backups:[]}
    if(path==='/api/health')return {ready:true}
    if(path==='/api/runtime/status')return {uptimeMs:1000,activeTasks:0,recovering:false}
    if(path==='/api/system/package')return {package:{available:false,version:'1',os:'darwin',arch:'arm64'}}
    if(path==='/api/system/logs?limit=50')return {entries:[]}
    throw new Error(`unexpected API request ${path}`)
  })
  render(<SettingsAndSystem />)
  fireEvent.click(screen.getByRole('button',{name:'安全与备份'}))
  expect(await screen.findByText('访问状态未知；请刷新重试')).toBeVisible()
  expect(screen.queryByText('访问令牌已配置')).toBeNull()
  fireEvent.click(screen.getByRole('button',{name:'外观与快捷键'}))
  expect(await screen.findByText('不可用；请刷新重试')).toBeVisible()
  fireEvent.click(screen.getByRole('button',{name:'模型与权限'}))
  const sandbox=screen.getByLabelText('文件与命令沙盒')
  const policy=screen.getByLabelText('操作审批')
  expect(sandbox).toBeDisabled()
  expect(policy).toBeDisabled()

  infoValue={version:'5.0.0',os:'darwin',arch:'arm64',listenAddress:'0.0.0.0:8787',localOnly:false,dataDirectory:'/tmp/simo',databasePath:'/tmp/simo/simo.db',backupDirectory:'/tmp/simo/backups'}
  fireEvent.click(screen.getByRole('button',{name:'刷新状态'}))
  fireEvent.click(screen.getByRole('button',{name:'安全与备份'}))
  expect(await screen.findByText('非本机监听')).toBeVisible()
  expect(screen.queryByText('访问令牌已配置')).toBeNull()
  fireEvent.click(screen.getByRole('button',{name:'模型与权限'}))
  await waitFor(()=>expect(screen.getAllByText('服务未返回有效权限策略；请刷新重试').length).toBeGreaterThan(0))

  permissionState='forbidden'
  fireEvent.click(screen.getByRole('button',{name:'重试读取权限'}))
  await waitFor(()=>expect(screen.getAllByText('403 forbidden').length).toBeGreaterThan(0))
  expect(sandbox).toBeDisabled()
  expect(policy).toBeDisabled()
  permissionState='valid'
  fireEvent.click(screen.getByRole('button',{name:'重试读取权限'}))
  await waitFor(()=>expect(screen.getByLabelText('文件与命令沙盒')).toBeEnabled())
  expect(screen.getByLabelText('文件与命令沙盒')).toHaveValue('read-only')
  expect(screen.getByLabelText('操作审批')).toHaveValue('ask')
})

it('shows when a preference only applies in memory and persists it when storage recovers', async () => {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/api/settings/model') return { model }
    if (path === '/api/system/info') return info
    if (path === '/api/system/backups') return { backups: [] }
    if (path === '/api/permissions?sessionId=main') return { sandbox: 'read-only', approval: 'ask' }
    if (path === '/api/health') return { ready: true }
    if (path === '/api/runtime/status') return { uptimeMs: 1000, activeTasks: 0, recovering: false }
    if (path.startsWith('/api/system/audit')) return { events: [], nextBefore: 0 }
    if (path.startsWith('/api/system/logs')) return { entries: [] }
    if (path === '/api/system/package') return { package: { available: false, version: '5', os: 'darwin', arch: 'arm64' } }
    throw new Error(`unexpected ${path}`)
  })
  render(<SettingsAndSystem />)
  await screen.findByText('mock / integration-model')
  fireEvent.click(screen.getByRole('button', { name: '外观与快捷键' }))
  const write = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('storage denied') })
  fireEvent.change(screen.getByLabelText('主题'), { target: { value: 'dark' } })
  expect(await screen.findByRole('alert')).toHaveTextContent('浏览器存储不可用')
  expect(screen.getByLabelText('主题')).toHaveValue('dark')
  expect(document.documentElement.dataset.theme).toBe('dark')

  write.mockRestore()
  fireEvent.click(screen.getByRole('button', { name: '重试保存偏好' }))
  await screen.findByText('偏好已保存并立即生效')
  expect(JSON.parse(localStorage.getItem('simo.preferences') ?? '{}')).toMatchObject({ theme: 'dark' })
  expect(screen.queryByRole('alert')).toBeNull()
})

it('recovers diagnostic logs, reads an older audit page, and downloads the available native package', async () => {
  let logReads=0
  let auditReads=0
  const calls:string[]=[]
  api.request.mockImplementation(async(path:string,init?:RequestInit)=>{
    calls.push(`${init?.method??'GET'} ${path}`)
    if(path==='/api/settings/model')return {model}
    if(path==='/api/permissions?sessionId=main')return {sandbox:'read-only',approval:'ask'}
    if(path==='/api/system/info')return info
    if(path==='/api/health')return {ready:true}
    if(path==='/api/runtime/status')return {uptimeMs:2000,activeTasks:0}
    if(path.startsWith('/api/system/audit')){if(path.includes('before='))return {events:[{id:1,type:'tool.call',at:1800000000000,tool:'web_fetch',result:'allow_once'}],nextBefore:0};if(++auditReads===2)throw new Error('audit temporarily unavailable');return {events:[{id:2,type:'system.model.changed',at:1800000000000,action:'model',result:'saved'}],nextBefore:2}}
    if(path==='/api/system/backups')return {backups:[]}
    if(path==='/api/system/package')return {package:{version:'5.0.0',os:'darwin',arch:'arm64',available:true,filename:'simo-portable.zip',size:512}}
    if(path==='/api/system/logs?limit=50'){if(++logReads===1)throw new Error('diagnostics temporarily offline');return {entries:[{id:9,at:1800000000000,level:'info',message:'service recovered'}]}}
    throw new Error(`unexpected API request ${init?.method??'GET'} ${path}`)
  })
  vi.stubGlobal('fetch',vi.fn(async()=>({ok:true,status:200,blob:async()=>new Blob(['package'])})))
  vi.stubGlobal('URL',Object.assign(URL,{createObjectURL:vi.fn(()=> 'blob:package'),revokeObjectURL:vi.fn()}))
  vi.spyOn(HTMLAnchorElement.prototype,'click').mockImplementation(()=>{})
  render(<SettingsAndSystem />)
  await screen.findByText('mock / integration-model')
  fireEvent.click(screen.getByRole('button',{name:'运维与安装'}))
  expect(await screen.findByText(/运行日志读取失败：diagnostics temporarily offline/)).toBeVisible()
  fireEvent.click(screen.getByRole('button',{name:'刷新日志'}))
  expect(await screen.findByText('service recovered')).toBeVisible()
  fireEvent.click(screen.getByRole('button',{name:'安全与备份'}))
  fireEvent.click(screen.getByRole('button',{name:'刷新'}))
  expect(await screen.findByRole('alert')).toHaveTextContent('audit temporarily unavailable')
  fireEvent.click(screen.getByRole('button',{name:'刷新'}))
  expect(await screen.findByText('system.model.changed')).toBeVisible()
  fireEvent.click(await screen.findByRole('button',{name:'加载更早记录'}))
  expect(await screen.findByText('tool.call')).toBeVisible()
  expect(calls).toContain('GET /api/system/audit?limit=50&before=2')
  fireEvent.click(screen.getByRole('button',{name:'运维与安装'}))
  fireEvent.click(screen.getByRole('button',{name:'下载校验版便携包'}))
  expect(await screen.findByText(/便携包已下载/)).toBeVisible()
  expect(fetch).toHaveBeenCalledWith('/api/system/package/download')
})

it('clears stale runtime, audit and log data during failed reads and shows loading before retry', async () => {
  let failRuntime = false
  let failHealth = false
  let failAudit = false
  let failLogs = false
  let holdAudit = false
  let holdLogs = false
  let releaseAudit: (() => void) | undefined
  let releaseLogs: (() => void) | undefined
  api.request.mockImplementation(async (path: string) => {
    if (path === '/api/settings/model') return { model }
    if (path === '/api/permissions?sessionId=main') return { sandbox: 'read-only', approval: 'ask' }
    if (path === '/api/system/info') return info
    if (path === '/api/system/backups') return { backups: [] }
    if (path === '/api/system/package') return { package: { version: '5', os: 'darwin', arch: 'arm64', available: false } }
    if (path === '/api/health') {
      if (failHealth) throw new Error('health denied')
      return { ready: true }
    }
    if (path === '/api/runtime/status') {
      if (failRuntime) throw new Error('runtime denied')
      return { uptimeMs: 2000, activeTasks: 2, recovering: false }
    }
    if (path.startsWith('/api/system/audit')) {
      if (holdAudit) return new Promise(resolve => { releaseAudit = () => resolve({ events: [{ id: 11, type: 'permission.changed', at: 1800000000000 }], nextBefore: 0 }) })
      if (failAudit) throw new Error('audit denied')
      return { events: [{ id: 10, type: 'tool.call', at: 1800000000000 }], nextBefore: 0 }
    }
    if (path.startsWith('/api/system/logs')) {
      if (holdLogs) return new Promise(resolve => { releaseLogs = () => resolve({ entries: [{ id: 12, at: 1800000000000, level: 'info', message: 'logs restored' }] }) })
      if (failLogs) throw new Error('logs denied')
      return { entries: [{ id: 9, at: 1800000000000, level: 'info', message: 'old log' }] }
    }
    throw new Error(`unexpected ${path}`)
  })

  render(<SettingsAndSystem />)
  await screen.findByText('mock / integration-model')
  fireEvent.click(screen.getByRole('button', { name: '安全与备份' }))
  expect(await screen.findByText('tool.call')).toBeVisible()
  holdAudit = true
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  expect(await screen.findByRole('status')).toHaveTextContent('正在读取审计记录')
  expect(screen.queryByText('tool.call')).toBeNull()
  await act(async () => { releaseAudit?.() })
  expect(await screen.findByText('permission.changed')).toBeVisible()
  holdAudit = false
  failAudit = true
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('audit denied')
  expect(screen.queryByText('permission.changed')).toBeNull()

  fireEvent.click(screen.getByRole('button', { name: '运维与安装' }))
  expect(await screen.findByText('活动任务 2')).toBeVisible()
  expect(screen.getByText('运行时 正常')).toBeVisible()
  failRuntime = true
  failHealth = true
  fireEvent.click(screen.getByRole('button', { name: '刷新运行状态' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('runtime denied')
  expect(screen.queryByText('运行时 正常')).toBeNull()
  expect(screen.getByText(/健康状态读取失败：health denied/)).toBeVisible()
  failRuntime = false
  failHealth = false
  fireEvent.click(screen.getByRole('button', { name: '刷新运行状态' }))
  expect(await screen.findByText('活动任务 2')).toBeVisible()
  expect(screen.getByText('健康检查通过')).toBeVisible()

  expect(await screen.findByText('old log')).toBeVisible()
  holdLogs = true
  fireEvent.click(screen.getByRole('button', { name: '刷新日志' }))
  expect(await screen.findByRole('status')).toHaveTextContent('正在读取运行日志')
  expect(screen.queryByText('old log')).toBeNull()
  await act(async () => { releaseLogs?.() })
  expect(await screen.findByText('logs restored')).toBeVisible()
  holdLogs = false
  failLogs = true
  fireEvent.click(screen.getByRole('button', { name: '刷新日志' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('logs denied')
  expect(screen.queryByText('logs restored')).toBeNull()
})

it('keeps the active model visible after a failed save, then stages the accepted model for restart', async () => {
  let saves=0
  const calls:string[]=[]
  api.request.mockImplementation(async(path:string,init?:RequestInit)=>{
    calls.push(`${init?.method??'GET'} ${path}`)
    if(path==='/api/settings/model'&&init?.method==='PUT'){
      if(++saves===1)throw new Error('model selection service unavailable')
      const selected=JSON.parse(String(init.body)).name
      return {model:{...model,pending:{mode:'mock',name:selected},restartRequired:true}}
    }
    if(path==='/api/settings/model')return {model}
    if(path==='/api/permissions?sessionId=main')return {sandbox:'read-only',approval:'ask'}
    if(path==='/api/system/info')return info
    if(path==='/api/health')return {ready:true}
    if(path==='/api/runtime/status')return {uptimeMs:1,activeTasks:0}
    if(path.startsWith('/api/system/audit'))return {events:[],nextBefore:0}
    if(path==='/api/system/backups')return {backups:[]}
    throw new Error(`unexpected API request ${init?.method??'GET'} ${path}`)
  })
  render(<SettingsAndSystem />)
  expect(await screen.findByText('mock / integration-model')).toBeVisible()
  const input=screen.getByDisplayValue('integration-model')
  fireEvent.change(input,{target:{value:'integration-model-next'}})
  fireEvent.click(screen.getByRole('button',{name:'保存模型设置'}))
  expect(await screen.findByRole('alert')).toHaveTextContent('model selection service unavailable')
  expect(screen.getByText('mock / integration-model')).toBeVisible()
  fireEvent.click(screen.getByRole('button',{name:'保存模型设置'}))
  expect(await screen.findByText(/配置已暂存/)).toBeVisible()
  expect(screen.getByText(/待应用：mock \/ integration-model-next/)).toBeVisible()
  expect(input).toHaveValue('integration-model-next')
  expect(calls.filter(call=>call==='PUT /api/settings/model')).toHaveLength(2)
})

it('opens capability management from the data and capabilities settings section', async () => {
  const onOpenTools = vi.fn()
  render(<SettingsAndSystem onOpenTools={onOpenTools} />)
  await screen.findByText('mock / integration-model')
  fireEvent.click(screen.getByRole('button', { name: '数据与能力' }))
  fireEvent.click(screen.getByRole('button', { name: '打开工具与能力' }))
  expect(onOpenTools).toHaveBeenCalledOnce()
})

it('keeps backup and package operations recoverable after real API and download failures', async () => {
  let createFails = true
  let downloadFails = true
  let importFails = true
  let restoreFails = true
  let cancelFails = true
  let packageFails = true
  let pending = false
  const calls: string[] = []
  api.request.mockImplementation(async (path: string, init?: RequestInit) => {
    calls.push(`${init?.method ?? 'GET'} ${path}`)
    if (path === '/api/settings/model') return { model }
    if (path === '/api/permissions?sessionId=main') return { sandbox: 'read-only', approval: 'ask' }
    if (path === '/api/system/info') return info
    if (path === '/api/health') return { ready: true }
    if (path === '/api/runtime/status') return { uptimeMs: 1, activeTasks: 0 }
    if (path.startsWith('/api/system/audit')) return { events: [], nextBefore: 0 }
    if (path === '/api/system/backups' && init?.method === 'POST') {
      if (createFails) throw new Error('backup disk is full')
      return { backup: { id: 'retry-backup', kind: 'manual' } }
    }
    if (path === '/api/system/backups/retry-backup/restore') {
      if (restoreFails) throw new Error('restore checkpoint is busy')
      pending = true
      return { pending: { id: 'retry-backup', kind: 'manual' }, restartRequired: true }
    }
    if (path === '/api/system/backups/pending' && init?.method === 'DELETE') {
      if (cancelFails) throw new Error('recovery journal is busy')
      pending = false
      return { ok: true }
    }
    if (path === '/api/system/backups') return { backups: [{ id: 'retry-backup', kind: 'manual', createdAt: 1800000000000, size: 512, available: true }], pending: pending ? { id: 'retry-backup', kind: 'manual' } : undefined }
    if (path === '/api/system/backups/import') return { ok: true }
    if (path === '/api/system/package') return { package: { version: '5.0.0', os: 'darwin', arch: 'arm64', available: true, filename: 'simo.zip' } }
    if (path === '/api/system/logs?limit=50') return { entries: [] }
    throw new Error(`unexpected API request ${init?.method ?? 'GET'} ${path}`)
  })
  let downloadCount = 0
  vi.stubGlobal('fetch', vi.fn(async (path: string) => {
    if (path === '/api/system/backups/retry-backup/download') {
      downloadCount++
      return downloadFails && downloadCount === 1
        ? { ok: false, status: 503, blob: async () => new Blob() }
        : { ok: true, status: 200, blob: async () => new Blob(['backup']) }
    }
    if (path === '/api/system/backups/import') {
      if (importFails) return { ok: false, status: 422, blob: async () => new Blob() }
      return { ok: true, status: 201, blob: async () => new Blob() }
    }
    if (path === '/api/system/package/download') {
      return packageFails
        ? { ok: false, status: 503, blob: async () => new Blob() }
        : { ok: true, status: 200, blob: async () => new Blob(['package']) }
    }
    throw new Error(`unexpected download ${path}`)
  }))
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:retry'), revokeObjectURL: vi.fn() }))
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
  render(<SettingsAndSystem />)
  await screen.findByText('mock / integration-model')
  fireEvent.click(screen.getByRole('button', { name: '数据与能力' }))
  fireEvent.click(screen.getByRole('button', { name: '立即备份' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('backup disk is full')
  createFails = false
  fireEvent.click(screen.getByRole('button', { name: '立即备份' }))
  await screen.findByText('备份已创建')

  const download = await screen.findByRole('button', { name: '下载' })
  fireEvent.click(download)
  expect(await screen.findByRole('alert')).toHaveTextContent('下载失败（503）')
  downloadFails = false
  fireEvent.click(download)
  await screen.findByText('备份文件已下载')

  const file = new File(['archive'], 'restore.zip', { type: 'application/zip' })
  const input = screen.getByLabelText('导入备份') as HTMLInputElement
  fireEvent.change(input, { target: { files: [] } })
  expect(fetch).not.toHaveBeenCalledWith('/api/system/backups/import', expect.anything())
  fireEvent.change(input, { target: { files: [file] } })
  expect(await screen.findByRole('alert')).toHaveTextContent('导入失败（422）')
  importFails = false
  fireEvent.change(input, { target: { files: [file] } })
  await screen.findByText('备份已导入')

  fireEvent.click(await screen.findByRole('button', { name: '恢复' }))
  fireEvent.click(screen.getByRole('button', { name: '返回' }))
  expect(screen.queryByRole('dialog')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: '恢复' }))
  fireEvent.click(screen.getByRole('button', { name: '确认暂存恢复' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('restore checkpoint is busy')
  restoreFails = false
  fireEvent.click(screen.getByRole('button', { name: '恢复' }))
  fireEvent.click(screen.getByRole('button', { name: '确认暂存恢复' }))
  await screen.findByText(/恢复已暂存/)

  fireEvent.click(screen.getByRole('button', { name: '取消暂存' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('recovery journal is busy')
  cancelFails = false
  fireEvent.click(screen.getByRole('button', { name: '取消暂存' }))
  await screen.findByText('已取消暂存恢复')

  fireEvent.click(screen.getByRole('button', { name: '运维与安装' }))
  fireEvent.click(screen.getByRole('button', { name: '下载校验版便携包' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('安装包下载失败（503）')
  packageFails = false
  fireEvent.click(screen.getByRole('button', { name: '下载校验版便携包' }))
  await screen.findByText(/便携包已下载/)
  expect(calls).toContain('POST /api/system/backups')
  expect(calls).toContain('POST /api/system/backups/retry-backup/restore')
})

it('recovers catalog, MCP, detail, policy, approval and execution failures without stale controls', async () => {
  let mcpFails = true
  let refreshFails = true
  let detailFails = true
  let toggleFails = true
  let runFails = true
  let approvalFails = true
  let pending = true
  let enabled = true
  let pageFails = true
  let mcpActionFails = true
  let mcpAvailable = false
  const calls: string[] = []
  const cap = { id: 'native.inspect', name: 'Inspect native', description: 'Safe registered action', kind: 'native', level: 'L2', enabled, available: true }
  api.request.mockImplementation(async (path: string, init?: RequestInit) => {
    calls.push(`${init?.method ?? 'GET'} ${path}`)
    if (path === '/api/capabilities?q=Inspect%20native') return { capabilities: [{ ...cap, enabled }], categories: [], nextCursor: 'next' }
    if (path === '/api/capabilities?cursor=next' || path === '/api/capabilities?cursor=next&q=Inspect%20native') {
      if (pageFails) throw new Error('catalog page unavailable')
      return { capabilities: [{ id: 'native.second', name: 'Inspect second', description: 'Second safe action', kind: 'native', level: 'L2', enabled: true, available: true }], categories: [], nextCursor: '' }
    }
    if (path === '/api/capabilities' || path === '/api/capabilities/refresh') {
      if (path.endsWith('/refresh') && refreshFails) throw new Error('catalog scan failed')
      return { capabilities: [{ ...cap, enabled }], categories: [{ id: 'root', name: 'Local tools', level: 'L0', available: true }], nextCursor: 'next' }
    }
    if (path === '/api/approvals?sessionId=main') return { approvals: pending ? [{ id: 'approval-safe', tool: cap.id, args: '{}', status: 'pending', risk: 'R1', sandbox: 'read-only' }] : [] }
    if (path === '/api/capabilities/mcp') {
      if (mcpFails) throw new Error('MCP registry temporarily unavailable')
      return { servers: [{ id: 'probe', name: 'Probe service', transport: 'stdio', enabled: false, available: mcpAvailable, toolCount: mcpAvailable ? 1 : 0 }] }
    }
    if (path === '/api/capabilities/mcp/probe/check') {
      if (mcpActionFails) throw new Error('MCP handshake failed')
      mcpAvailable = true
      return {}
    }
    if (path === '/api/capabilities/native.inspect' && init?.method === 'PUT') {
      if (toggleFails) throw new Error('policy store unavailable')
      enabled = JSON.parse(String(init.body)).enabled
      return {}
    }
    if (path === '/api/capabilities/native.inspect') {
      if (detailFails) throw new Error('detail service offline')
      return { capability: { ...cap, enabled, schema: { type: 'object', properties: {} }, source: 'built-in', scope: 'local', version: '1.0.0', risk: 'R1' } }
    }
    if (path === '/api/capabilities/native.inspect/run') {
      if (runFails) throw new Error('execution service unavailable')
      return { result: 'inspect:done' }
    }
    if (path === '/api/approvals/approval-safe?sessionId=main' && init?.method === 'POST') {
      if (approvalFails) throw new Error('approval service unavailable')
      pending = false
      return { status: 'denied' }
    }
    throw new Error(`unexpected API request ${init?.method ?? 'GET'} ${path}`)
  })
  render(<ToolsCapabilities />)
  expect(await screen.findByText('Inspect native')).toBeVisible()
  expect(await screen.findByText(/MCP 服务状态读取失败：MCP registry temporarily unavailable/)).toBeVisible()
  const search = screen.getByLabelText('搜索能力')
  fireEvent.change(search, { target: { value: 'Inspect native' } })
  fireEvent.keyDown(search, { key: 'Enter' })
  await waitFor(() => expect(calls).toContain('GET /api/capabilities?q=Inspect%20native'))
  mcpFails = false
  fireEvent.click(screen.getByRole('button', { name: /^刷新$/ }))
  await waitFor(() => expect(screen.queryByText(/MCP 服务状态读取失败/)).toBeNull())

  fireEvent.click(screen.getByRole('button', { name: '加载更多能力' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('catalog page unavailable')
  pageFails = false
  fireEvent.click(screen.getByRole('button', { name: '加载更多能力' }))
  await screen.findByText('Inspect second')

  fireEvent.click(screen.getByRole('button', { name: '检查连接' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('MCP handshake failed')
  mcpActionFails = false
  fireEvent.click(screen.getByRole('button', { name: '检查连接' }))
  await screen.findByText('连接检查已完成')

  fireEvent.click(screen.getByRole('button', { name: '刷新能力目录' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('catalog scan failed')
  expect(screen.queryByText('Inspect native')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Inspect native启用' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Inspect native停用' })).toBeNull()
  refreshFails = false
  fireEvent.click(screen.getByRole('button', { name: '刷新能力目录' }))
  await screen.findByText('能力清单已从本机服务刷新')
  expect(search).toHaveValue('Inspect native')

  const row = screen.getByText('Inspect native').closest('.capability-row') as HTMLElement
  fireEvent.click(within(row).getByRole('button', { name: '详情' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('detail service offline')
  detailFails = false
  fireEvent.click(within(row).getByRole('button', { name: '详情' }))
  expect(await screen.findByRole('dialog')).toHaveTextContent('参数结构')
  fireEvent.click(screen.getByRole('button', { name: '关闭' }))

  fireEvent.click(within(row).getByRole('button', { name: 'Inspect native停用' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('policy store unavailable')
  toggleFails = false
  fireEvent.click(within(row).getByRole('button', { name: 'Inspect native停用' }))
  await screen.findByText('Inspect native 已停用')

  fireEvent.click(screen.getByRole('button', { name: '仅本次允许' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('approval service unavailable')
  approvalFails = false
  fireEvent.click(screen.getByRole('button', { name: '拒绝' }))
  await screen.findByText('已拒绝本次操作')

  const runButton = within(row).getByRole('button', { name: '运行' })
  // Re-enable via the server before testing an executable action.
  fireEvent.click(within(row).getByRole('button', { name: 'Inspect native启用' }))
  await screen.findByText('Inspect native 已启用')
  fireEvent.click(within(row).getByRole('button', { name: '运行' }))
  fireEvent.click(screen.getByRole('button', { name: '提交执行' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('execution service unavailable')
  runFails = false
  fireEvent.click(screen.getByRole('button', { name: '提交执行' }))
  await screen.findByText('inspect:done')
  fireEvent.click(screen.getByRole('button', { name: '关闭' }))
  expect(screen.queryByText('inspect:done')).toBeNull()
  expect(calls).toContain('POST /api/capabilities/refresh')
  expect(calls).toContain('PUT /api/capabilities/native.inspect')
  expect(calls).toContain('POST /api/capabilities/native.inspect/run')
  expect(runButton).toBeTruthy()
})

it('rejects malformed permission writes safely and retries audit and backup reads', async () => {
  let writeCount = 0
  let auditPageFails = true
  let backupReads = 0
  const calls: string[] = []
  api.request.mockImplementation(async (path: string, init?: RequestInit) => {
    calls.push(`${init?.method ?? 'GET'} ${path}`)
    if (path === '/api/settings/model') return { model }
    if (path === '/api/permissions?sessionId=main') return { sandbox: 'workspace-write', approval: 'ask' }
    if (path === '/api/permissions' && init?.method === 'POST') {
      writeCount++
      return writeCount === 1 ? { sandbox: 'invalid', approval: 'ask' } : { sandbox: 'danger-full-access', approval: 'ask' }
    }
    if (path === '/api/system/info') return info
    if (path === '/api/health') return { ready: true }
    if (path === '/api/runtime/status') return { uptimeMs: 1, activeTasks: 0 }
    if (path === '/api/system/audit?limit=50') return { events: [{ id: 2, type: 'config.saved', at: 1800000000000 }], nextBefore: 2 }
    if (path === '/api/system/audit?limit=50&before=2') {
      if (auditPageFails) throw new Error('audit page unavailable')
      return { events: [{ id: 1, type: 'permission.changed', at: 1799999999000 }], nextBefore: 0 }
    }
    if (path === '/api/system/backups' && init?.method === 'POST') return { backup: { id: 'new-checkpoint', kind: 'manual' } }
    if (path === '/api/system/backups') {
      backupReads++
      if (backupReads === 2) throw new Error('backup index unavailable')
      return { backups: [{ id: 'recovered-index', kind: 'manual', createdAt: 1800000000000, size: 2048, available: true }] }
    }
    if (path === '/api/system/logs?limit=50') return { entries: [] }
    if (path === '/api/system/package') return { package: { version: '5.0.0', os: 'darwin', arch: 'arm64', available: false, reason: 'not configured' } }
    throw new Error(`unexpected API request ${init?.method ?? 'GET'} ${path}`)
  })
  vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true)
  render(<SettingsAndSystem />)
  await screen.findByText('mock / integration-model')
  fireEvent.change(screen.getByLabelText('操作审批'), { target: { value: 'auto' } })
  expect(await screen.findByRole('alert')).toHaveTextContent('服务未返回有效权限策略；请刷新重试')
  expect(screen.getByLabelText('操作审批')).toBeDisabled()
  fireEvent.click(screen.getByRole('button', { name: '重试读取权限' }))
  await waitFor(() => expect(screen.getByLabelText('操作审批')).toBeEnabled())
  fireEvent.change(screen.getByLabelText('文件与命令沙盒'), { target: { value: 'danger-full-access' } })
  await waitFor(() => expect(window.confirm).toHaveBeenCalledTimes(1))
  expect(writeCount).toBe(1)
  fireEvent.change(screen.getByLabelText('文件与命令沙盒'), { target: { value: 'danger-full-access' } })
  await screen.findByText('权限策略已保存')
  expect(writeCount).toBe(2)

  fireEvent.click(screen.getByRole('button', { name: '数据与能力' }))
  fireEvent.click(screen.getByRole('button', { name: '立即备份' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('backup index unavailable')
  fireEvent.click(screen.getByRole('button', { name: '立即备份' }))
  await screen.findByText('recovered-index')
  fireEvent.click(screen.getByRole('button', { name: '安全与备份' }))
  fireEvent.click(screen.getByRole('button', { name: '加载更早记录' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('audit page unavailable')
  auditPageFails = false
  fireEvent.click(screen.getByRole('button', { name: '加载更早记录' }))
  await screen.findByText('permission.changed')
  expect(calls).toContain('GET /api/system/audit?limit=50&before=2')
})

it('shows a damaged backup as unavailable and prevents download or restore attempts', async () => {
  const calls: string[] = []
  api.request.mockImplementation(async (path: string, init?: RequestInit) => {
    calls.push(`${init?.method ?? 'GET'} ${path}`)
    if (path === '/api/settings/model') return { model }
    if (path === '/api/permissions?sessionId=main') return { sandbox: 'read-only', approval: 'ask' }
    if (path === '/api/system/info') return info
    if (path === '/api/health') return { ready: true }
    if (path === '/api/runtime/status') return { uptimeMs: 0, activeTasks: 0 }
    if (path.startsWith('/api/system/audit')) return { events: [], nextBefore: 0 }
    if (path === '/api/system/backups') return { backups: [{ id: 'damaged-zip', kind: 'manual', size: -1, available: false, reason: 'archive checksum does not match' }] }
    if (path === '/api/system/package') return { package: { version: '5.0.0', os: 'darwin', arch: 'arm64', available: false, filename: 'invalid-package.zip', size: -1 } }
    if (path === '/api/system/logs?limit=50') return { entries: [] }
    throw new Error(`unexpected API request ${init?.method ?? 'GET'} ${path}`)
  })
  render(<SettingsAndSystem />)
  await screen.findByText('mock / integration-model')
  fireEvent.click(screen.getByRole('button', { name: '数据与能力' }))
  expect(await screen.findByText('archive checksum does not match')).toBeVisible()
  const row = screen.getByText('damaged-zip').closest('.backup-row') as HTMLElement
  expect(within(row).getByRole('button', { name: '下载' })).toBeDisabled()
  expect(within(row).getByRole('button', { name: '恢复' })).toBeDisabled()
  expect(calls.some(call => call.includes('damaged-zip'))).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: '运维与安装' }))
  expect(await screen.findByText('invalid-package.zip · 大小未知')).toBeVisible()
})

it.each(['success','failure'])('discards a delayed permission write after changing the session (%s)', async outcome => {
  let settle!: () => void
  const delayed=new Promise((resolve,reject)=>{
    settle=()=>outcome==='success'?resolve({sandbox:'workspace-write',approval:'never'}):reject(new Error('old write failed'))
  })
  let childReads=0
  let completeFirst!: () => void
  const firstRead=new Promise(resolve=>{completeFirst=()=>resolve({sandbox:'workspace-write',approval:'never'})})
  api.request.mockImplementation(async(path:string,init?:RequestInit)=>{
    if(path==='/api/settings/model')return {model}
    if(path==='/api/system/info')return info
    if(path==='/api/system/backups')return {backups:[]}
    if(path==='/api/health')return {ready:true}
    if(path==='/api/runtime/status')return {uptimeMs:1,activeTasks:0}
    if(path.startsWith('/api/system/audit'))return {events:[],nextBefore:0}
    if(path==='/api/system/logs?limit=50')return {entries:[]}
    if(path==='/api/system/package')return {package:{version:'5',os:'darwin',arch:'arm64',available:false}}
    if(path==='/api/permissions?sessionId=main')return {sandbox:'workspace-write',approval:'ask'}
    if(path==='/api/permissions?sessionId=child') {
      childReads++
      if(childReads===1)return firstRead
      if(childReads===2)throw new Error('child read failed')
      return {sandbox:'read-only',approval:'ask'}
    }
    if(path==='/api/permissions' && init?.method==='POST')return delayed
    throw new Error('unexpected '+path)
  })
  render(<SettingsAndSystem />)
  const session=await screen.findByLabelText('作用会话')
  const approval=screen.getByLabelText('操作审批')
  const change=(value:string)=>{
    fireEvent.change(session,{target:{value}})
    expect(approval).toBeDisabled()
    fireEvent.blur(session)
  }
  fireEvent.change(approval,{target:{value:'never'}})
  change('child')
  change('main')
  change('child')
  await screen.findByRole('button',{name:'重试读取权限'})
  await act(async()=>{completeFirst();settle()})
  expect(screen.queryByText('权限策略已保存')).not.toBeInTheDocument()
  expect(screen.queryAllByText('old write failed')).toHaveLength(0)
  expect(screen.getAllByText('child read failed').length).toBeGreaterThan(0)
  expect(approval).toBeDisabled()
  expect(approval).toHaveValue('')
  fireEvent.click(screen.getByRole('button',{name:'重试读取权限'}))
  await waitFor(()=>expect(approval).toBeEnabled())
  expect(approval).toHaveValue('ask')
  expect(screen.getByLabelText('文件与命令沙盒')).toHaveValue('read-only')
  expect(screen.queryAllByText('child read failed')).toHaveLength(0)
})
