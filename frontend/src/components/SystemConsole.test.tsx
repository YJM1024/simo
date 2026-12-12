import { beforeEach, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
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

it('scans the registry and reloads the submitted search without resetting it', async () => {
  const defaultRequest = api.request.getMockImplementation()!
  api.request.mockImplementation((path: string, init?: RequestInit) => path === '/api/capabilities?q=web_search'
    ? Promise.resolve({ capabilities: [cap] }) : defaultRequest(path, init))
  render(<ToolsCapabilities />)
  await screen.findByText('联网搜索')
  fireEvent.change(screen.getByLabelText('搜索能力'), { target: { value: 'web_search' } })
  fireEvent.click(screen.getByRole('button', { name: '搜索' }))
  await screen.findByText('联网搜索')
  fireEvent.click(screen.getByRole('button', { name: '刷新能力目录' }))
  await screen.findByText('能力清单已从本机服务刷新')
  expect(screen.getByLabelText('搜索能力')).toHaveValue('web_search')
  expect(screen.getByText('联网搜索')).toBeVisible()
  expect(screen.queryByText('Skills 扫描')).toBeNull()
  expect(api.request.mock.calls.filter(([path]) => path === '/api/capabilities?q=web_search')).toHaveLength(2)
})

it('keeps a cleared search when the preceding filtered read completes later', async () => {
  let finishPreviousSearch!: (response: { capabilities: typeof cap[] }) => void
  const previousSearch = new Promise<{ capabilities: typeof cap[] }>(resolve => { finishPreviousSearch = resolve })
  const defaultRequest = api.request.getMockImplementation()!
  api.request.mockImplementation((path: string, init?: RequestInit) => path === '/api/capabilities?q=web_search'
    ? previousSearch : defaultRequest(path, init))
  render(<ToolsCapabilities />)
  await screen.findByText('Skills 扫描')
  const input = screen.getByLabelText('搜索能力')
  fireEvent.change(input, { target: { value: 'web_search' } })
  fireEvent.keyDown(input, { key: 'Enter' })
  await waitFor(() => expect(api.request).toHaveBeenCalledWith('/api/capabilities?q=web_search'))
  fireEvent.click(screen.getByRole('button', { name: '清除搜索' }))
  await screen.findByText('Skills 扫描')
  await act(async () => { finishPreviousSearch({ capabilities: [cap] }) })
  expect(input).toHaveValue('')
  expect(screen.getByText('Skills 扫描')).toBeVisible()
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

it('keeps a later connection error when an earlier scan succeeds and reloads the catalog', async () => {
  const service = { id: 'echo', name: 'Echo MCP', transport: 'stdio', enabled: true, available: true, toolCount: 1 }
  let finishScan!: (value: { capabilities: typeof cap[] }) => void
  const scan = new Promise<{ capabilities: typeof cap[] }>(resolve => { finishScan = resolve })
  const defaultRequest = api.request.getMockImplementation()!
  api.request.mockImplementation(async (path: string, init?: RequestInit) => {
    if (path === '/api/capabilities/refresh') return scan
    if (path === '/api/capabilities/mcp') return { servers: [service] }
    if (path === '/api/capabilities/mcp/echo/check') throw new Error('MCP connection check failed')
    return defaultRequest(path, init)
  })

  render(<ToolsCapabilities />)
  await screen.findByText('Echo MCP')
  fireEvent.click(screen.getByRole('button', { name: '刷新能力目录' }))
  fireEvent.click(screen.getByRole('button', { name: '检查连接' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('MCP connection check failed')
  await act(async () => { finishScan({ capabilities: [cap] }) })
  expect(await screen.findByText('联网搜索')).toBeVisible()
  expect(screen.getByRole('alert')).toHaveTextContent('MCP connection check failed')
  expect(screen.queryByText('能力清单已从本机服务刷新')).toBeNull()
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

it('fails closed on malformed system and permission responses, then reloads the selected session', async () => {
  let validSystem = false
  let validOtherPermission = false
  let permissionWrites = 0
  const requests: string[] = []
  api.request.mockImplementation(async (path: string, init?: RequestInit) => {
    requests.push(`${init?.method ?? 'GET'} ${path}`)
    if (path === '/api/settings/model' && init?.method === 'PUT') throw new Error('model write denied')
    if (path === '/api/settings/model') return { model }
    if (path === '/api/permissions?sessionId=main') return validSystem ? { sandbox: 'read-only', approval: 'ask' } : { sandbox: 'read-only' }
    if (path === '/api/permissions?sessionId=other') return validOtherPermission ? { mode: 'workspace-write', policy: 'auto' } : {}
    if (path === '/api/permissions' && init?.method === 'POST') {
      if (++permissionWrites === 1) return {}
      const patch = JSON.parse(String(init.body))
      return { sandbox: patch.sandbox ?? 'workspace-write', approval: patch.approval ?? 'auto' }
    }
    if (path === '/api/system/info') return validSystem ? info : {}
    if (path === '/api/health') return { ready: true }
    if (path === '/api/runtime/status') return { uptimeMs: 1, activeTasks: 0 }
    if (path.startsWith('/api/system/audit')) return { events: [], nextBefore: 0 }
    if (path === '/api/system/backups') return { backups: [] }
    if (path === '/api/system/package') return { package: { version: '4.2.0', os: 'darwin', arch: 'arm64', available: false } }
    if (path.startsWith('/api/system/logs')) return { entries: [] }
    throw new Error(`unexpected ${path} ${init?.method ?? 'GET'}`)
  })
  render(<SettingsAndSystem />)
  expect(await screen.findByText('系统信息服务未返回有效状态；请刷新重试')).toBeVisible()
  validSystem = true
  expect(screen.queryByText('令牌保护')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  await screen.findByText('mock / simo-test')
  expect(screen.getByLabelText('文件与命令沙盒')).not.toBeDisabled()
  fireEvent.change(screen.getByDisplayValue('simo-test'), { target: { value: 'rejected-model' } })
  fireEvent.click(screen.getByRole('button', { name: '保存模型设置' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('model write denied')
  const sessionInput = screen.getByLabelText('作用会话')
  fireEvent.change(sessionInput, { target: { value: 'other' } })
  fireEvent.blur(sessionInput)
  await waitFor(() => expect(requests).toContain('GET /api/permissions?sessionId=other'))
  expect(screen.getByLabelText('文件与命令沙盒')).toBeDisabled()
  validOtherPermission = true
  fireEvent.click(screen.getByRole('button', { name: '重试读取权限' }))
  await waitFor(() => expect(screen.getByLabelText('文件与命令沙盒')).not.toBeDisabled())
  expect(screen.getByLabelText('文件与命令沙盒')).toHaveValue('workspace-write')
  fireEvent.change(screen.getByLabelText('操作审批'), { target: { value: 'never' } })
  expect(await screen.findByRole('alert')).toHaveTextContent('有效权限策略')
  expect(screen.getByLabelText('操作审批')).toBeDisabled()
  fireEvent.click(screen.getByRole('button', { name: '刷新状态' }))
  await waitFor(() => expect(screen.getByLabelText('操作审批')).not.toBeDisabled())
  expect(screen.getByLabelText('操作审批')).toHaveValue('ask')
  fireEvent.change(screen.getByLabelText('文件与命令沙盒'), { target: { value: 'read-only' } })
  await screen.findByText('权限策略已保存')
  expect(screen.getByLabelText('文件与命令沙盒')).toHaveValue('read-only')
})

it('writes permission changes only to the selected session scope', async () => {
  const policies: Record<string, { sandbox: string; approval: string }> = {
    main: { sandbox: 'read-only', approval: 'ask' },
    child: { sandbox: 'workspace-write', approval: 'ask' },
  }
  const writes: Array<Record<string, string>> = []
  api.request.mockImplementation(async (path: string, init?: RequestInit) => {
    if (path === '/api/settings/model') return { model }
    if (path === '/api/system/info') return info
    if (path === '/api/system/backups') return { backups: [] }
    if (path === '/api/health') return { ready: true }
    if (path === '/api/runtime/status') return { uptimeMs: 1000, activeTasks: 0, recovering: false }
    if (path.startsWith('/api/system/audit')) return { events: [], nextBefore: 0 }
    if (path.startsWith('/api/system/logs')) return { entries: [] }
    if (path === '/api/system/package') return { package: { version: '5', os: 'darwin', arch: 'arm64', available: false } }
    if (path.startsWith('/api/permissions?sessionId=')) {
      const id = decodeURIComponent(path.split('sessionId=')[1] ?? 'main')
      return policies[id]
    }
    if (path === '/api/permissions' && init?.method === 'POST') {
      const write = JSON.parse(String(init.body)) as Record<string, string>
      writes.push(write)
      const { sessionId, ...patch } = write
      policies[sessionId] = { ...policies[sessionId], ...patch }
      return policies[sessionId]
    }
    throw new Error(`unexpected ${init?.method ?? 'GET'} ${path}`)
  })

  render(<SettingsAndSystem />)
  await screen.findByText('mock / simo-test')
  const session = screen.getByLabelText('作用会话')
  fireEvent.change(session, { target: { value: 'child' } })
  fireEvent.blur(session)
  await waitFor(() => expect(screen.getByLabelText('文件与命令沙盒')).toHaveValue('workspace-write'))
  fireEvent.change(screen.getByLabelText('操作审批'), { target: { value: 'never' } })
  await screen.findByText('权限策略已保存')

  expect(writes).toEqual([expect.objectContaining({ sessionId: 'child', approval: 'never' })])
  expect(policies.main).toEqual({ sandbox: 'read-only', approval: 'ask' })
  expect(policies.child).toEqual({ sandbox: 'workspace-write', approval: 'never' })
  fireEvent.change(session, { target: { value: 'main' } })
  expect(screen.queryByText('权限策略已保存')).not.toBeInTheDocument()
  expect(screen.getByLabelText('操作审批')).toBeDisabled()
  fireEvent.blur(session)
  await waitFor(() => expect(screen.getByLabelText('操作审批')).toHaveValue('ask'))
  expect(screen.getByLabelText('操作审批')).toBeEnabled()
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
  fireEvent.change(screen.getByLabelText('导入备份'),{target:{files:[]}})
  fireEvent.click(screen.getByRole('button',{name:'下载'}))
  expect(await screen.findByRole('alert')).toHaveTextContent('下载失败（400）')
  fireEvent.change(screen.getByLabelText('导入备份'),{target:{files:[file]}})
  expect(await screen.findByRole('alert')).toHaveTextContent('导入失败（400）')
  fireEvent.click(screen.getByRole('button',{name:'恢复'}))
  fireEvent.click(screen.getByRole('button',{name:'确认暂存恢复'}))
  expect(await screen.findByRole('alert')).toHaveTextContent('restore blocked')
  vi.unstubAllGlobals()
})

it('completes backup creation, download, import, restore, and portable package download', async () => {
  const calls: string[] = []
  let restorePending = false
  let failBackupRefresh = false
  let failCancelRestore = true
  let backupPosts = 0
  api.request.mockImplementation(async (path: string, init?: RequestInit) => {
    calls.push(`${init?.method ?? 'GET'} ${path}`)
    if (path === '/api/settings/model') return { model }
    if (path === '/api/permissions?sessionId=main') return { sandbox: 'read-only', approval: 'ask' }
    if (path === '/api/system/info') return info
    if (path === '/api/health') return { ready: true }
    if (path === '/api/runtime/status') return { uptimeMs: 1, activeTasks: 0 }
    if (path.startsWith('/api/system/audit')) return { events: [], nextBefore: 0 }
    if (path.startsWith('/api/system/logs')) return { entries: [], nextBefore: 0 }
    if (path === '/api/system/backups' && init?.method === 'POST') { failBackupRefresh = ++backupPosts === 1; return { backup: { ...backup, id: `backup-created-${backupPosts}` } } }
    if (path === '/api/system/backups') {
      if (failBackupRefresh) { failBackupRefresh = false; throw new Error('backup refresh failed') }
      return { backups: [{ ...backup, id: 'backup-imported' }, { ...backup, id: 'backup-small', size: 500 }, { ...backup, id: 'backup-invalid', size: -1 }], ...(restorePending ? { pending: { id: 'backup-imported', kind: 'restore' } } : {}) }
    }
    if (path === '/api/system/backups/import') return { backup: { ...backup, id: 'backup-imported' } }
    if (path === '/api/system/backups/backup-imported/restore') { restorePending = true; return { pending: { id: 'backup-imported', kind: 'restore' }, restartRequired: true } }
    if (path === '/api/system/backups/pending' && init?.method === 'DELETE') {
      if (failCancelRestore) { failCancelRestore = false; throw new Error('cancel restore failed') }
      restorePending = false
      return { ok: true }
    }
    if (path === '/api/system/package') return { package: { version: '4.2.0', os: 'darwin', arch: 'arm64', available: true, filename: 'simo-portable.zip', size: 4096 } }
    throw new Error(`unexpected ${path} ${init?.method ?? 'GET'}`)
  })
  const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:simo-test')
  const revokeObjectURL = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
  const anchorClick = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
  let downloadCalls = 0
  vi.stubGlobal('fetch', vi.fn().mockImplementation(async (input: RequestInfo | URL) => {
    if (String(input) === '/api/system/backups/import') return new Response('imported', { status: 200 })
    return new Response('verified archive', { status: ++downloadCalls === 2 ? 503 : 200 })
  }))
  render(<SettingsAndSystem />)
  await screen.findByText('mock / simo-test')
  fireEvent.click(screen.getByRole('button', { name: '数据与能力' }))
  fireEvent.click(screen.getByRole('button', { name: '立即备份' }))
  await screen.findByText('备份已创建')
  expect(await screen.findByRole('alert')).toHaveTextContent('backup refresh failed')
  fireEvent.click(screen.getByRole('button', { name: '立即备份' }))
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  expect(calls).toContain('POST /api/system/backups')
  expect(await screen.findByText(/500 B/)).toBeVisible()
  expect(await screen.findByText(/大小未知/)).toBeVisible()
  fireEvent.click(screen.getAllByRole('button', { name: '下载' })[0])
  await screen.findByText('备份文件已下载')
  expect(fetch).toHaveBeenCalledWith('/api/system/backups/backup-imported/download')
  const file = new File(['verified'], 'incoming.zip', { type: 'application/zip' })
  fireEvent.change(screen.getByLabelText('导入备份'), { target: { files: [file] } })
  await screen.findByText('备份已导入')
  const importedRow = screen.getByText('backup-imported').closest('.backup-row') as HTMLElement
  fireEvent.click(within(importedRow).getByRole('button', { name: '恢复' }))
  fireEvent.click(screen.getByRole('button', { name: '返回' }))
  expect(screen.queryByRole('dialog')).toBeNull()
  fireEvent.click(within(importedRow).getByRole('button', { name: '恢复' }))
  fireEvent.click(screen.getByRole('button', { name: '确认暂存恢复' }))
  await screen.findByText(/恢复已暂存/)
  fireEvent.click(screen.getByRole('button', { name: '取消暂存' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('cancel restore failed')
  fireEvent.click(screen.getByRole('button', { name: '取消暂存' }))
  await screen.findByText('已取消暂存恢复')
  fireEvent.click(screen.getByRole('button', { name: '运维与安装' }))
  fireEvent.click(screen.getByRole('button', { name: '下载校验版便携包' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('安装包下载失败（503）')
  fireEvent.click(screen.getByRole('button', { name: '下载校验版便携包' }))
  await screen.findByText(/便携包已下载/)
  expect(fetch).toHaveBeenCalledWith('/api/system/package/download')
  expect(createObjectURL).toHaveBeenCalledTimes(2)
  expect(revokeObjectURL).toHaveBeenCalledTimes(2)
  expect(anchorClick).toHaveBeenCalledTimes(2)
})

it('shows audit and runtime-log refresh errors and recovers on retry', async () => {
  let initialAudit = true
  let initialLogs = true
  let failAuditRefresh = false
  let failMoreAudit = true
  let failLogRefresh = false
  api.request.mockImplementation(async (path: string) => {
    if (path === '/api/settings/model') return { model }
    if (path === '/api/permissions?sessionId=main') return { sandbox: 'read-only', approval: 'ask' }
    if (path === '/api/system/info') return info
    if (path === '/api/health') return { ready: true }
    if (path === '/api/runtime/status') return { uptimeMs: 3000, activeTasks: 0 }
    if (path.startsWith('/api/system/audit')) {
      if (path.includes('before=')) {
        if (failMoreAudit) { failMoreAudit = false; throw new Error('older audit page failed') }
        return { events: [{ id: 2, type: 'tool.call', at: 1800000000000, tool: 'read', result: 'deny' }], nextBefore: 0 }
      }
      if (initialAudit) { initialAudit = false; return { events: [], nextBefore: 3 } }
      if (failAuditRefresh) { failAuditRefresh = false; throw new Error('audit refresh failed') }
      return { events: [{ id: 4, type: 'permission.changed', at: 1800000000000, result: 'saved' }], nextBefore: 3 }
    }
    if (path === '/api/system/backups') return { backups: [] }
    if (path === '/api/system/package') return { package: { version: '4.2.0', os: 'darwin', arch: 'arm64', available: false, reason: 'not packaged' } }
    if (path.startsWith('/api/system/logs')) {
      if (initialLogs) { initialLogs = false; return { entries: [] } }
      if (failLogRefresh) { failLogRefresh = false; throw new Error('logs refresh failed') }
      return { entries: [{ id: 3, at: 1800000000000, level: 'info', message: 'runtime ready' }] }
    }
    throw new Error(`unexpected ${path}`)
  })
  render(<SettingsAndSystem />)
  await screen.findByText('mock / simo-test')
  fireEvent.click(screen.getByRole('button', { name: '安全与备份' }))
  failAuditRefresh = true
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('audit refresh failed')
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  expect(await screen.findByText('permission.changed')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '加载更早记录' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('older audit page failed')
  fireEvent.click(screen.getByRole('button', { name: '加载更早记录' }))
  expect(await screen.findByText('read')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '运维与安装' }))
  failLogRefresh = true
  fireEvent.click(screen.getByRole('button', { name: '刷新日志' }))
  expect(await screen.findByText('运行日志读取失败：logs refresh failed')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '刷新日志' }))
  expect(await screen.findByText('runtime ready')).toBeVisible()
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
  expect(await screen.findByText('能力清单已从本机服务刷新')).toBeTruthy()
})

it('keeps capability, detail, MCP, approval, and run failures recoverable', async () => {
  let failMore = true
  let failDetail = true
  let failToggle = true
  let failRefresh = true
  let failMcpCheck = true
  let failApproval = true
  let failRun = true
  let approvalResolved = false
  const primary = { ...cap, id: 'safe-search', name: 'Safe search', enabled: true }
  const secondary = { ...cap, id: 'read_only', name: 'Read only', kind: 'native', enabled: false, available: false, reason: 'not available' }
  api.request.mockImplementation(async (path: string, init?: RequestInit) => {
    if (path === '/api/capabilities' || path === '/api/capabilities?q=safe-search') return { capabilities: [primary, secondary], categories: [{ id: 'root', name: 'Root', level: 'L0', available: true }], nextCursor: 'next' }
    if (path === '/api/capabilities?cursor=next') {
      if (failMore) { failMore = false; throw new Error('next page failed') }
      return { capabilities: [{ ...cap, id: 'cli_version', name: 'CLI version', kind: 'cli' }], nextCursor: '' }
    }
    if (path === '/api/capabilities/safe-search' && init?.method === 'PUT') {
      if (failToggle) { failToggle = false; throw new Error('toggle denied') }
      return {}
    }
    if (path === '/api/capabilities/safe-search') {
      if (failDetail) { failDetail = false; throw new Error('detail unavailable') }
      return { capability: { ...primary, schema: { query: 'string' } } }
    }
    if (path === '/api/capabilities/safe-search/run') {
      if (failRun) { failRun = false; throw new Error('execution denied') }
      return { result: 'approval result' }
    }
    if (path === '/api/capabilities/refresh' && init?.method === 'POST') {
      if (failRefresh) { failRefresh = false; throw new Error('refresh failed') }
      return { capabilities: [primary], categories: [], nextCursor: '' }
    }
    if (path.startsWith('/api/approvals') && init?.method === 'POST') {
      if (failApproval) { failApproval = false; throw new Error('approval denied') }
      approvalResolved = true
      return { ok: true }
    }
    if (path.startsWith('/api/approvals')) return { approvals: approvalResolved ? [] : [{ id: 'approval-x', tool: 'safe-search', args: '{"query":"public"}', status: 'pending', createdAt: 1, expiresAt: 2 }] }
    if (path === '/api/capabilities/mcp') return { servers: [{ id: 'echo', name: 'Echo', transport: 'stdio', enabled: false, available: true, toolCount: 1 }] }
    if (path === '/api/capabilities/mcp/echo/check') {
      if (failMcpCheck) { failMcpCheck = false; throw new Error('MCP handshake failed') }
      return {}
    }
    if (path === '/api/capabilities/mcp/echo' && init?.method === 'PUT') return { server: { id: 'echo', name: 'Echo', transport: 'stdio', enabled: true, available: true, toolCount: 1 } }
    throw new Error(`unexpected ${init?.method ?? 'GET'} ${path}`)
  })
  render(<ToolsCapabilities />)
  await screen.findByText('Safe search')
  fireEvent.change(screen.getByLabelText('搜索能力'), { target: { value: 'safe-search' } })
  fireEvent.keyDown(screen.getByLabelText('搜索能力'), { key: 'Enter' })
  await waitFor(() => expect(api.request).toHaveBeenCalledWith('/api/capabilities?q=safe-search'))
  fireEvent.click(screen.getByRole('button', { name: '清除搜索' }))
  await waitFor(() => expect(screen.getByLabelText('搜索能力')).toHaveValue(''))
  fireEvent.click(screen.getByRole('button', { name: 'native' }))
  expect(await screen.findByText('Read only')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '全部' }))
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  await screen.findByText('Safe search')
  fireEvent.click(screen.getByRole('button', { name: '加载更多能力' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('next page failed')
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  await screen.findByText('Safe search')
  fireEvent.click(screen.getByRole('button', { name: '加载更多能力' }))
  expect(await screen.findByText('CLI version')).toBeVisible()
  const primaryRow = screen.getByText('Safe search').closest('.capability-row') as HTMLElement
  fireEvent.click(within(primaryRow).getByRole('button', { name: '详情' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('detail unavailable')
  fireEvent.click(within(primaryRow).getByRole('button', { name: '详情' }))
  expect(await screen.findByRole('dialog')).toHaveTextContent('参数结构')
  fireEvent.click(screen.getByRole('button', { name: '关闭' }))
  fireEvent.click(within(primaryRow).getByRole('button', { name: 'Safe search停用' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('toggle denied')
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  await screen.findByText('Safe search')
  const refreshedRow = screen.getByText('Safe search').closest('.capability-row') as HTMLElement
  fireEvent.click(within(refreshedRow).getByRole('button', { name: 'Safe search停用' }))
  await waitFor(() => expect(api.request).toHaveBeenCalledWith('/api/capabilities/safe-search', expect.objectContaining({ method: 'PUT' })))
  fireEvent.click(screen.getByRole('button', { name: '刷新能力目录' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('refresh failed')
  fireEvent.click(screen.getByRole('button', { name: '刷新能力目录' }))
  expect(await screen.findByText('能力清单已从本机服务刷新', { selector: '[role=status]' })).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '检查连接' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('MCP handshake failed')
  fireEvent.click(screen.getByRole('button', { name: '检查连接' }))
  expect(await screen.findByText('连接检查已完成', { selector: '[role=status]' })).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Echo启用' }))
  await waitFor(() => expect(api.request).toHaveBeenCalledWith('/api/capabilities/mcp/echo', expect.objectContaining({ method: 'PUT', body: '{"enabled":true}' })))
  fireEvent.click(screen.getByRole('button', { name: '拒绝' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('approval denied')
  fireEvent.click(screen.getByRole('button', { name: '拒绝' }))
  await screen.findByText('当前会话没有待处理审批。')
  fireEvent.click(screen.getByRole('button', { name: '运行' }))
  fireEvent.click(screen.getByRole('button', { name: '取消' }))
  fireEvent.click(screen.getByRole('button', { name: '运行' }))
  fireEvent.change(screen.getByLabelText('参数（JSON 对象）'), { target: { value: '[]' } })
  fireEvent.click(screen.getByRole('button', { name: '提交执行' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('参数必须是 JSON 对象')
  fireEvent.change(screen.getByLabelText('参数（JSON 对象）'), { target: { value: '{invalid' } })
  fireEvent.click(screen.getByRole('button', { name: '提交执行' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('参数必须是合法 JSON 对象')
  fireEvent.change(screen.getByLabelText('参数（JSON 对象）'), { target: { value: '{"query":"public"}' } })
  fireEvent.click(screen.getByRole('button', { name: '提交执行' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('execution denied')
  fireEvent.click(screen.getByRole('button', { name: '提交执行' }))
  expect(await screen.findByText('approval result')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: '关闭' }))
  expect(screen.queryByText('approval result')).toBeNull()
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
  expect(screen.getByText(/English is available for the main navigation and key controls in chat, workbench, schedules, teams, tools, and system settings/)).toBeVisible()
  first.unmount()

  render(<SettingsAndSystem />)
  expect(await screen.findByRole('heading', { name: 'Settings & system' })).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Appearance & shortcuts' }))
  expect(screen.getByLabelText('Interface language')).toHaveValue('en-US')
})
