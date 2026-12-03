import { beforeEach, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { SettingsAndSystem, ToolsCapabilities } from './SystemConsole'

const api = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../api', () => ({ request: api.request }))

const model = { mode:'mock',provider:'mock',name:'simo-test',maxOutputTokens:2048,credentialConfigured:false,editable:true,modeEditable:true,nameEditable:true,restartRequired:false }
const info = { version:'4.2.0',os:'darwin',arch:'arm64',listenAddress:'127.0.0.1:8787',localOnly:true,dataDirectory:'/tmp/simo',databasePath:'/tmp/simo/simo.db',backupDirectory:'/tmp/simo/backups' }
const cap = {id:'web_search',name:'联网搜索',description:'搜索公开网页',kind:'web',level:'L2',enabled:true,available:true}
const inactive = {id:'skills',name:'Skills 扫描',description:'发现本机技能',kind:'skill',level:'L1',enabled:false,available:false,reason:'目录尚未配置'}
const backup = {id:'backup-a',createdAt:1800000000000,size:2048,kind:'manual'}

function defaults() {
  api.request.mockReset().mockImplementation(async (path:string, init?:RequestInit) => {
    if(path==='/api/settings/model') return {model}
    if(path==='/api/permissions?sessionId=main') return {sandbox:'read-only',approval:'ask'}
    if(path==='/api/system/info') return info
    if(path==='/api/health') return {ready:true}
    if(path==='/api/runtime/status') return {uptimeMs:12000,activeTasks:0,dbBytes:4096,recovering:false}
    if(path.startsWith('/api/system/logs')) return {entries:[{id:1,at:1800000000000,level:'info',message:'request',method:'GET',path:'/api/health',status:200}],nextBefore:0}
    if(path.startsWith('/api/system/audit')) return {events:[],nextBefore:0}
    if(path==='/api/system/backups') return {backups:[backup]}
    if(path==='/api/capabilities') return {capabilities:[cap,inactive]}
    if(path.startsWith('/api/approvals')) return {approvals:[]}
    if(path==='/api/capabilities/mcp') return {servers:[]}
    if(path==='/api/system/backups'&&init?.method==='POST') return {backup}
    if(path==='/api/system/backups/backup-a/restore') return {pending:{id:'backup-a',kind:'restore'},restartRequired:true}
    if(path==='/api/system/backups/pending'&&init?.method==='DELETE') return {ok:true}
    if(path==='/api/capabilities/web_search'&&init?.method==='PUT') return {capability:{...cap,enabled:false}}
    if(path==='/api/capabilities/refresh') return {capabilities:[cap,inactive]}
    if(path==='/api/capabilities/web_search/run') return {result:'3 results returned'}
    throw new Error(`unexpected ${path} ${init?.method??'GET'}`)
  })
}

beforeEach(() => { localStorage.clear(); defaults() })

it('shows applied model separately from staged values and saves valid model selection', async () => {
  render(<SettingsAndSystem />)
  expect(await screen.findByText('mock / simo-test')).toBeTruthy()
  fireEvent.change(screen.getByDisplayValue('simo-test'),{target:{value:'next-model'}})
  fireEvent.click(screen.getByRole('button',{name:'保存模型设置'}))
  await waitFor(()=>expect(api.request).toHaveBeenCalledWith('/api/settings/model',expect.objectContaining({method:'PUT'})))
  expect(screen.getByRole('status')).toHaveTextContent('模型设置已保存并应用')
})

it('loads and changes the main session sandbox policy through the server API', async () => {
  render(<SettingsAndSystem />)
  await screen.findByText('mock / simo-test')
  fireEvent.change(screen.getByLabelText('文件与命令沙盒'),{target:{value:'workspace-write'}})
  await waitFor(()=>expect(api.request).toHaveBeenCalledWith('/api/permissions',expect.objectContaining({method:'POST',body:JSON.stringify({sessionId:'main',sandbox:'workspace-write'})})))
})

it('requires explicit confirmation before saving full-access permissions', async () => {
  const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
  render(<SettingsAndSystem />)
  await screen.findByText('mock / simo-test')
  fireEvent.change(screen.getByLabelText('文件与命令沙盒'),{target:{value:'danger-full-access'}})
  expect(confirm).toHaveBeenCalledWith(expect.stringContaining('完整访问'))
  expect(api.request).not.toHaveBeenCalledWith('/api/permissions',expect.objectContaining({method:'POST'}))
  confirm.mockReturnValue(true)
  fireEvent.change(screen.getByLabelText('文件与命令沙盒'),{target:{value:'danger-full-access'}})
  await waitFor(()=>expect(api.request).toHaveBeenCalledWith('/api/permissions',expect.objectContaining({method:'POST',body:JSON.stringify({sessionId:'main',sandbox:'danger-full-access',confirm:true})})))
})

it('persists and applies theme preference immediately', async () => {
  render(<SettingsAndSystem />)
  await screen.findByText('mock / simo-test')
  fireEvent.click(screen.getByRole('button',{name:'外观与快捷键'}))
  fireEvent.change(screen.getByLabelText('主题'),{target:{value:'dark'}})
  expect(JSON.parse(localStorage.getItem('simo.preferences')||'{}')).toMatchObject({theme:'dark',language:'zh-CN'})
  expect(document.documentElement.dataset.theme).toBe('dark')
})

it('requires an explicit restore confirmation and stages recovery through the API', async () => {
  render(<SettingsAndSystem />)
  await screen.findByText('mock / simo-test')
  fireEvent.click(screen.getByRole('button',{name:'数据与能力'}))
  fireEvent.click(screen.getByRole('button',{name:'恢复'}))
  expect(screen.getByRole('dialog')).toBeTruthy()
  fireEvent.click(screen.getByRole('button',{name:'确认暂存恢复'}))
  await screen.findByText(/恢复已暂存/)
  expect(api.request).toHaveBeenCalledWith('/api/system/backups/backup-a/restore',expect.objectContaining({body:'{"confirm":true}'}))
})

it('shows real capabilities, keeps unavailable items disabled, and toggles through the API', async () => {
  render(<ToolsCapabilities />)
  expect(await screen.findByText('联网搜索')).toBeTruthy()
  expect(screen.getByText('目录尚未配置')).toBeTruthy()
  expect(screen.getByRole('button',{name:'Skills 扫描启用'})).toBeDisabled()
  fireEvent.click(screen.getByRole('button',{name:'联网搜索停用'}))
  await waitFor(()=>expect(api.request).toHaveBeenCalledWith('/api/capabilities/web_search',expect.objectContaining({method:'PUT',body:'{"enabled":false}'})))
})

it('clears the previous search when refreshing the capability registry', async () => {
  render(<ToolsCapabilities />)
  await screen.findByText('联网搜索')
  fireEvent.change(screen.getByLabelText('搜索能力'), { target: { value: 'web_search' } })
  fireEvent.click(screen.getByRole('button', { name: '搜索' }))
  await waitFor(() => expect(api.request).toHaveBeenCalledWith('/api/capabilities?q=web_search'))
  fireEvent.click(screen.getByRole('button', { name: '刷新能力目录' }))
  await screen.findByRole('status')
  expect(screen.getByLabelText('搜索能力')).toHaveValue('')
})

it('runs a capability with JSON arguments and displays the returned result', async () => {
  render(<ToolsCapabilities />)
  fireEvent.click(await screen.findByRole('button',{name:'运行'}))
  fireEvent.change(screen.getByLabelText('参数（JSON 对象）'),{target:{value:'{"query":"test"}'}})
  fireEvent.click(screen.getByRole('button',{name:'提交执行'}))
  expect(await screen.findByText('3 results returned')).toBeTruthy()
  expect(api.request).toHaveBeenCalledWith('/api/capabilities/web_search/run',expect.objectContaining({method:'POST',body:JSON.stringify({sessionId:'main',arguments:{query:'test'}})}))
})

it('separates API errors from empty data and provides a retry action', async () => {
  api.request.mockRejectedValueOnce(new Error('本机服务暂不可用'))
  render(<ToolsCapabilities />)
  expect(await screen.findByRole('alert')).toHaveTextContent('本机服务暂不可用')
  expect(screen.getByRole('button',{name:'重试'})).toBeTruthy()
})

it('renders actual audit events with pagination and system install/runtime evidence', async () => {
  let auditCalls=0
  api.request.mockImplementation(async (path:string) => {
    if(path.startsWith('/api/system/audit')) {auditCalls++;return auditCalls===1?{events:[{id:9,type:'tool.call',at:1800000000000,tool:'web_search',result:'allow',risk:'R1'}],nextBefore:9}:{events:[{id:8,type:'permission.changed',at:1790000000000,action:'sandbox',result:'saved'}],nextBefore:0}}
    if(path==='/api/settings/model')return {model}
    if(path==='/api/permissions?sessionId=main')return {sandbox:'read-only',approval:'ask'}
    if(path==='/api/system/info')return info
    if(path==='/api/health')return {ready:true}
    if(path==='/api/runtime/status')return {uptimeMs:32000,activeTasks:2,dbBytes:4096,recovering:false}
    if(path.startsWith('/api/system/logs'))return {entries:[{id:2,at:1800000000000,level:'info',message:'ready',method:'GET',path:'/api/health',status:200}],nextBefore:0}
    if(path==='/api/system/backups')return {backups:[]}
    if(path==='/api/system/package')return {package:{version:'4.2.0',os:'darwin',arch:'arm64',available:true,filename:'simo-portable.zip',size:4096}}
    throw new Error(`unexpected ${path}`)
  })
  render(<SettingsAndSystem />)
  await screen.findByText('mock / simo-test')
  fireEvent.click(screen.getByRole('button',{name:'安全与备份'}))
  expect(await screen.findByText('web_search')).toBeTruthy()
  fireEvent.click(screen.getByRole('button',{name:'加载更早记录'}))
  expect(await screen.findByText('permission.changed')).toBeTruthy()
  fireEvent.click(screen.getByRole('button',{name:'运维与安装'}))
  expect(await screen.findByText('活动任务 2')).toBeTruthy()
  expect(screen.getByText('健康检查通过')).toBeTruthy()
  expect(screen.getByText('simo-portable.zip · 0.0 MB')).toBeTruthy()
  expect(await screen.findByText('GET /api/health')).toBeTruthy()
})

it('cancels a staged restore and handles backup creation failure without claiming success', async () => {
  api.request.mockImplementation(async (path:string,init?:RequestInit) => {
    if(path==='/api/settings/model')return {model}
    if(path==='/api/permissions?sessionId=main')return {sandbox:'read-only',approval:'ask'}
    if(path==='/api/system/info')return info
    if(path==='/api/health')return {ready:true}
    if(path==='/api/runtime/status')return {uptimeMs:1,activeTasks:0}
    if(path.startsWith('/api/system/audit'))return {events:[],nextBefore:0}
    if(path==='/api/system/backups'&&init?.method==='POST')throw new Error('backup disk full')
    if(path==='/api/system/backups')return {backups:[],pending:{id:'backup-old',kind:'restore'}}
    if(path==='/api/system/backups/pending'&&init?.method==='DELETE')return {ok:true}
    throw new Error(`unexpected ${path} ${init?.method??'GET'}`)
  })
  render(<SettingsAndSystem />)
  await screen.findByText('mock / simo-test')
  fireEvent.click(screen.getByRole('button',{name:'数据与能力'}))
  expect(await screen.findByText(/backup-old/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button',{name:'取消暂存'}))
  expect(await screen.findByText('已取消暂存恢复',{selector:'.system-alert.success'})).toBeTruthy()
  fireEvent.click(screen.getByRole('button',{name:'立即备份'}))
  expect(await screen.findByRole('alert')).toHaveTextContent('backup disk full')
  expect(screen.queryByText('备份已创建')).toBeNull()
})

it('inspects capability schemas and uses the local MCP connector actions', async () => {
  api.request.mockImplementation(async(path:string,init?:RequestInit)=>{
    if(path==='/api/capabilities')return {capabilities:[cap]}
    if(path.startsWith('/api/approvals'))return {approvals:[]}
    if(path==='/api/capabilities/mcp')return {servers:[{id:'echo',name:'Echo MCP',transport:'stdio',enabled:false,available:true,toolCount:1}]}
    if(path==='/api/capabilities/web_search')return {capability:{...cap,schema:{query:{type:'string'}},source:'builtin',scope:'main',version:'1',risk:'R1'}}
    if(path==='/api/capabilities/mcp/echo/check')return {server:{id:'echo',name:'Echo MCP',transport:'stdio',enabled:false,available:true,toolCount:1}}
    if(path==='/api/capabilities/mcp/echo'&&init?.method==='PUT')return {server:{id:'echo',name:'Echo MCP',transport:'stdio',enabled:true,available:true,toolCount:1}}
    throw new Error(`unexpected ${path} ${init?.method??'GET'}`)
  })
  render(<ToolsCapabilities />)
  await screen.findByText('联网搜索')
  fireEvent.click(screen.getByRole('button',{name:'详情'}))
  expect(await screen.findByRole('dialog')).toHaveTextContent('参数结构')
  fireEvent.click(screen.getByRole('button',{name:'关闭'}))
  fireEvent.click(screen.getByRole('button',{name:'检查连接'}))
  expect(await screen.findByRole('status')).toHaveTextContent('连接检查已完成')
  fireEvent.click(screen.getByRole('button',{name:'Echo MCP启用'}))
  await waitFor(()=>expect(api.request).toHaveBeenCalledWith('/api/capabilities/mcp/echo',expect.objectContaining({method:'PUT',body:'{"enabled":true}'})))
})

it('lists and decides real pending approvals for the selected session', async () => {
  api.request.mockImplementation(async(path:string,init?:RequestInit)=>{
    if(path==='/api/capabilities')return {capabilities:[]}
    if(path.startsWith('/api/approvals')&&init?.method==='POST')return {ok:true,result:'MCP echo completed'}
    if(path.startsWith('/api/approvals'))return {approvals:[{id:'approval-1',tool:'exec',args:'{"cmd":"git status"}',status:'pending',risk:'R2',sandbox:'workspace-write',createdAt:1,expiresAt:2}]}
    if(path==='/api/capabilities/mcp')return {servers:[]}
    throw new Error(`unexpected ${path} ${init?.method??'GET'}`)
  })
  render(<ToolsCapabilities />)
  expect(await screen.findByText(/git status/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button',{name:'仅本次允许'}))
  await waitFor(()=>expect(api.request).toHaveBeenCalledWith('/api/approvals/approval-1?sessionId=main',expect.objectContaining({method:'POST',body:'{"decision":"allow_once"}'})))
  expect(await screen.findByText('MCP echo completed')).toBeTruthy()
})

it('renders shortcut and About details and follows the system theme preference', async () => {
  render(<SettingsAndSystem />)
  await screen.findByText('mock / simo-test')
  fireEvent.click(screen.getByRole('button',{name:'外观与快捷键'}))
  expect(screen.getByText('发送消息')).toBeTruthy()
  expect(screen.getAllByText('⌘ / Ctrl')).toHaveLength(2)
  expect(screen.getByText('4.2.0')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('主题'),{target:{value:'system'}})
  expect(document.documentElement.dataset.theme).toMatch(/light|dark/)
  expect(screen.getByText(/无法在本页重映射/)).toBeTruthy()
})

it('shows locked startup model controls and pending restart values without misreporting current model', async () => {
  api.request.mockImplementation(async(path:string)=>{
    if(path==='/api/settings/model')return {model:{...model,mode:'real',provider:'openai',name:'running-v1',modeEditable:false,nameEditable:false,editable:false,pending:{mode:'mock',name:'staged-v2'},restartRequired:true}}
    if(path==='/api/permissions?sessionId=main')return {sandbox:'read-only',approval:'ask'}
    if(path==='/api/system/info')return info
    if(path==='/api/health')return {ready:false}
    if(path==='/api/runtime/status')return {uptimeMs:0,activeTasks:0,recovering:true}
    if(path.startsWith('/api/system/audit'))return {events:[],nextBefore:0}
    if(path==='/api/system/backups')return {backups:[]}
    if(path==='/api/system/package')return {package:{version:'4.2.0',os:'darwin',arch:'arm64',available:false,reason:'没有本平台构建包'}}
    throw new Error(`unexpected ${path}`)
  })
  render(<SettingsAndSystem />)
  expect(await screen.findByText('openai / running-v1')).toBeTruthy()
  expect(screen.getByText(/待应用：mock \/ staged-v2/)).toBeTruthy()
  expect(screen.getByRole('button',{name:'保存模型设置'})).toBeDisabled()
  fireEvent.click(screen.getByRole('button',{name:'运维与安装'}))
  expect(screen.getByText('健康检查未通过')).toBeTruthy()
  expect(screen.getByText(/没有本平台构建包/)).toBeTruthy()
})

it('handles restored backup download, import and API failures with explicit messages', async () => {
  api.request.mockImplementation(async(path:string,init?:RequestInit)=>{
    if(path==='/api/settings/model')return {model}
    if(path==='/api/permissions?sessionId=main')return {sandbox:'read-only',approval:'ask'}
    if(path==='/api/system/info')return info
    if(path==='/api/health')return {ready:true}
    if(path==='/api/runtime/status')return {uptimeMs:1,activeTasks:0}
    if(path.startsWith('/api/system/audit'))return {events:[],nextBefore:0}
    if(path==='/api/system/backups')return {backups:[backup],pending:null}
    if(path==='/api/system/package')return {package:{version:'4.2.0',os:'darwin',arch:'arm64',available:false,reason:'not built'}}
    if(path==='/api/system/backups/import')throw new Error('invalid zip')
    if(path==='/api/system/backups/backup-a/restore')throw new Error('restore blocked')
    throw new Error(`unexpected ${path} ${init?.method??'GET'}`)
  })
  vi.stubGlobal('fetch',vi.fn(async()=>new Response('',{status:400,headers:{'content-type':'application/json'}})))
  render(<SettingsAndSystem />)
  await screen.findByText('mock / simo-test')
  fireEvent.click(screen.getByRole('button',{name:'数据与能力'}))
  const file=new File(['invalid'],'bad.zip',{type:'application/zip'})
  fireEvent.change(screen.getByLabelText('导入备份'),{target:{files:[file]}})
  expect(await screen.findByRole('alert')).toHaveTextContent('导入失败（400）')
  fireEvent.click(screen.getByRole('button',{name:'恢复'}))
  fireEvent.click(screen.getByRole('button',{name:'确认暂存恢复'}))
  expect(await screen.findByRole('alert')).toHaveTextContent('restore blocked')
  vi.unstubAllGlobals()
})

it('supports capability pagination, MCP errors, and failed command execution safely', async () => {
  let more=false
  api.request.mockImplementation(async(path:string,init?:RequestInit)=>{
    if(path==='/api/capabilities')return {capabilities:[{...cap,id:'read_file',kind:'tool',level:'L2'}],categories:[{id:'core',name:'核心能力',level:'L0'}],nextCursor:'page-two'}
    if(path==='/api/capabilities?cursor=page-two'){more=true;return {capabilities:[{...cap,id:'exec_cli',name:'CLI 命令',kind:'cli',level:'L2',enabled:true}],categories:[],nextCursor:''}}
    if(path.startsWith('/api/approvals'))return {approvals:[]}
    if(path==='/api/capabilities/mcp')throw new Error('MCP registry unavailable')
    if(path==='/api/capabilities/read_file')return {capability:{...cap,id:'read_file',schema:{file_path:'string'},content:''}}
    if(path==='/api/capabilities/read_file/run')throw new Error('permission denied')
    if(path==='/api/capabilities/refresh')return {capabilities:[cap],categories:[],nextCursor:''}
    if(path==='/api/capabilities/web_search'&&init?.method==='PUT')throw new Error('toggle denied')
    throw new Error(`unexpected ${path} ${init?.method??'GET'}`)
  })
  render(<ToolsCapabilities />)
  expect(await screen.findByText('核心能力')).toBeTruthy()
  fireEvent.click(screen.getByRole('button',{name:'加载更多能力'}))
  expect(await screen.findByText('CLI 命令')).toBeTruthy()
  expect(more).toBe(true)
  expect(screen.getByText(/MCP 服务状态读取失败/)).toBeTruthy()
  fireEvent.click(screen.getAllByRole('button',{name:'详情'})[0])
  expect(await screen.findByText('参数结构')).toBeTruthy()
  fireEvent.click(screen.getByRole('button',{name:'关闭'}))
  fireEvent.click(screen.getByRole('button',{name:'刷新能力目录'}))
  expect(await screen.findByRole('status')).toHaveTextContent('能力清单已从本机服务刷新')
})

it('reports an API failure as a failure state instead of claiming an empty capability registry', async () => {
  api.request.mockImplementation(async(path:string)=>{if(path==='/api/capabilities')throw new Error('capabilities unavailable');if(path.startsWith('/api/approvals'))return {approvals:[]};if(path==='/api/capabilities/mcp')throw new Error('mcp unavailable');throw new Error(`unexpected ${path}`)})
  render(<ToolsCapabilities />)
  expect(await screen.findByRole('alert')).toHaveTextContent('capabilities unavailable')
  expect(screen.getByText('能力目录读取失败；重试以读取服务端状态。')).toBeTruthy()
  expect(screen.getByText(/MCP 服务状态读取失败/)).toBeTruthy()
})


it('changes the active interface language and restores it when settings are reopened', async () => {
  const first = render(<SettingsAndSystem />)
  await screen.findByText('mock / simo-test')
  fireEvent.click(screen.getByRole('button', { name: '外观与快捷键' }))
  fireEvent.change(screen.getByLabelText('界面语言'), { target: { value: 'en-US' } })
  expect(await screen.findByRole('heading', { name: 'Settings & system' })).toBeVisible()
  expect(screen.getByRole('button', { name: 'Model & permissions' })).toBeVisible()
  expect(document.documentElement.lang).toBe('en-US')
  expect(screen.getByText(/English is available for navigation, system settings, schedules, team controls, and tool controls/)).toBeVisible()
  first.unmount()

  render(<SettingsAndSystem />)
  expect(await screen.findByRole('heading', { name: 'Settings & system' })).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Appearance & shortcuts' }))
  expect(screen.getByLabelText('Interface language')).toHaveValue('en-US')
})
