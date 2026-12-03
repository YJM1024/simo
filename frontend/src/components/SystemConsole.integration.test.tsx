import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { SettingsAndSystem, ToolsCapabilities } from './SystemConsole'

const api = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../api', () => ({ request: api.request }))
afterEach(() => { cleanup(); localStorage.clear(); vi.restoreAllMocks(); vi.unstubAllGlobals() })

const model = {mode:'mock',provider:'mock',name:'integration-model',maxOutputTokens:2048,credentialConfigured:false,editable:true,modeEditable:true,nameEditable:true,restartRequired:false}
const info = {version:'5.0.0',os:'darwin',arch:'arm64',listenAddress:'127.0.0.1:8787',localOnly:true,dataDirectory:'/tmp/simo',databasePath:'/tmp/simo/simo.db',backupDirectory:'/tmp/simo/backups'}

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
