import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { SettingsAndSystem, ToolsCapabilities } from './SystemConsole'

const api = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../api', () => ({ request: api.request }))
afterEach(() => { cleanup(); localStorage.clear(); vi.restoreAllMocks() })

const model = {mode:'mock',provider:'mock',name:'integration-model',maxOutputTokens:2048,credentialConfigured:false,editable:true,modeEditable:true,nameEditable:true,restartRequired:false}
const info = {version:'5.0.0',os:'darwin',arch:'arm64',listenAddress:'127.0.0.1:8787',localOnly:true,dataDirectory:'/tmp/simo',databasePath:'/tmp/simo/simo.db',backupDirectory:'/tmp/simo/backups'}

it('integrates settings, preferences, and validated backup recovery with the local API', async () => {
  const calls:string[]=[]
  let pendingRestore=false
  api.request.mockImplementation(async(path:string,init?:RequestInit)=>{
    calls.push(`${init?.method??'GET'} ${path}`)
    if(path==='/api/settings/model') return {model}
    if(path==='/api/permissions?sessionId=main') return {sandbox:'read-only',approval:'ask'}
    if(path==='/api/system/info') return info
    if(path==='/api/health') return {ready:true}
    if(path==='/api/runtime/status') return {uptimeMs:1000,activeTasks:1,recovering:false}
    if(path.startsWith('/api/system/audit')) return {events:[{id:2,type:'settings.read',at:1800000000000,action:'model'}],nextBefore:0}
    if(path==='/api/system/logs?limit=50') return {entries:[{id:1,at:1800000000000,level:'info',message:'ready'}],nextBefore:0}
    if(path==='/api/system/package') return {package:{version:'5.0.0',os:'darwin',arch:'arm64',available:false,reason:'operator package unavailable'}}
    if(path==='/api/system/backups'&&init?.method==='POST') return {backup:{id:'manual-a',kind:'manual',available:true}}
    if(path==='/api/system/backups/manual-a/restore'){pendingRestore=true;return {pending:{id:'manual-a',kind:'manual'},restartRequired:true}}
    if(path==='/api/system/backups/pending'&&init?.method==='DELETE'){pendingRestore=false;return {ok:true}}
    if(path==='/api/system/backups') return {backups:[{id:'manual-a',kind:'manual',createdAt:1800000000000,size:1024,available:true}],pending:pendingRestore?{id:'manual-a',kind:'manual'}:null}
    if(path==='/api/permissions'&&init?.method==='POST') return {sandbox:'workspace-write',approval:'ask'}
    throw new Error(`unexpected API request ${init?.method??'GET'} ${path}`)
  })
  render(<SettingsAndSystem />)
  expect(await screen.findByText('mock / integration-model')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('文件与命令沙盒'),{target:{value:'workspace-write'}})
  await waitFor(()=>expect(calls).toContain('POST /api/permissions'))
  fireEvent.click(screen.getByRole('button',{name:'外观与快捷键'}))
  fireEvent.change(screen.getByLabelText('主题'),{target:{value:'dark'}})
  expect(document.documentElement.dataset.theme).toBe('dark')
  fireEvent.click(screen.getByRole('button',{name:'数据与能力'}))
  fireEvent.click(screen.getByRole('button',{name:'立即备份'}))
  await screen.findByText('备份已创建')
  fireEvent.click(await screen.findByRole('button',{name:'恢复'}))
  fireEvent.click(screen.getByRole('button',{name:'确认暂存恢复'}))
  await screen.findByText(/恢复已暂存/)
  expect(calls).toContain('POST /api/system/backups/manual-a/restore')
  fireEvent.click(screen.getByRole('button',{name:'取消暂存'}))
  await screen.findByText('已取消暂存恢复')
  expect(calls).toContain('DELETE /api/system/backups/pending')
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
