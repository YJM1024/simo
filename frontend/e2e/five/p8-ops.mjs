import assert from 'node:assert/strict'

export async function run({page,baseURL,check,snapshot}) {
  const button=(name,scope=page)=>scope.getByRole('button',{name,exact:true})
  const card=name=>page.locator('article.system-card').filter({
    has:page.getByRole('heading',{name,exact:true}),
  })
  const audit=card('系统与工具审计')
  const runtime=card('健康检查与运行时状态')
  const logs=card(/最近运行日志/)
  const loading=page.getByText('正在读取设置与运行状态…',{exact:true})
  const auditPath='/api/system/audit'
  const logsPath='/api/system/logs'
  const runtimePath='/api/runtime/status'
  const healthPath='/api/health'
  const table=scope=>scope.locator('tbody tr')
  const statusFor=code=>new RegExp('请求失败[（(]'+code+'[）)]|没有权限|权限不足|无权')
  const enter=async name=>{
    await button('设置与系统').click()
    await button(name).click()
    await loading.waitFor({state:'hidden'})
  }
  const request=(path,method='GET')=>res=>res.request().method()===method && new URL(res.url()).pathname===path
  const actionResponse=(path,action,method='GET')=>Promise.all([page.waitForResponse(request(path,method)),action()])
    .then(([response])=>response)
  async function read(path) {
    const response=await page.request.get(baseURL+path)
    assert.equal(response.status(),200,path)
    return response.json()
  }
  async function body(response,status=200) {
    assert.equal(response.status(),status,response.url())
    return response.json()
  }
  async function controlled(path,reply,action,verify) {
    const matcher=url=>url.pathname===path
    const handler=route=>route.request().method()==='GET'?route.fulfill(reply):route.continue()
    await page.route(matcher,handler)
    try {
      const response=await actionResponse(path,action)
      assert.equal(response.status(),reply.status)
      await verify()
    } finally {
      await page.unroute(matcher,handler)
    }
  }
  async function hold(path,action,verify) {
    let continueRead
    const gate=new Promise(resolve=>{continueRead=resolve})
    const matcher=url=>url.pathname===path
    const handler=async route=>{
      await gate
      await route.continue()
    }
    await page.route(matcher,handler)
    const completed=page.waitForResponse(request(path))
    try {
      await Promise.all([page.waitForRequest(req=>req.method()==='GET' && matcher(new URL(req.url()))),action()])
      await verify()
    } finally {
      continueRead()
      try { await completed } finally { await page.unroute(matcher,handler) }
    }
  }
  function review(observed,problems) {
    if(problems.length) {
      const error=new Error(problems.join('。'))
      error.observed=observed
      throw error
    }
    return observed
  }
  const auditCells=()=>table(audit).evaluateAll(rows=>rows.map(row=>[...row.cells].map(cell=>cell.innerText)))
  async function auditMatches(events) {
    const expected=await page.evaluate(data=>data.map(event=>[
      new Date(event.at).toLocaleString(),
      event.type, event.tool || event.action || event.sessionId || '—',
      event.result || '已记录', event.risk || '—',
    ]),events)
    const matched=await page.waitForFunction(values=>{
      const actual=[...document.querySelectorAll('.system-card')].find(section=>
        section.querySelector('h2')?.innerText==='系统与工具审计')
      const rows=[...actual?.querySelectorAll('tbody tr')??[]].map(row=>[...row.cells].map(cell=>cell.innerText))
      return JSON.stringify(rows)===JSON.stringify(values)
    },expected)
    assert(matched)
    assert.deepEqual(await auditCells(),expected)
  }

  await check({id:'AC-SYS-005-02',scope:'full',title:'真实空审计队列、延时、500、403 与重试原事件的唯一性',run:async()=>{
    await enter('安全与备份')
    await audit.getByText('暂无审计事件',{exact:true}).waitFor()
    const initial=await read(auditPath)
    assert.deepEqual(initial.events,[])
    await snapshot('全新本机审计目录实际为空')
    await enter('数据与能力')
    const backup=await actionResponse('/api/system/backups',()=>button('立即备份').click(),'POST')
    const created=await body(backup,201)
    assert(created.backup?.id)
    await enter('安全与备份')
    const refresh=()=>button('刷新',audit).click()
    const known=await body(await actionResponse(auditPath,refresh))
    assert(known.events.some(event=>event.type==='system.backup.created'))
    await auditMatches(known.events)
    const before=known.events.map(event=>event.id)
    const observed={backupId:created.backup.id,originalAuditIds:before,errors:[]}
    const problems=[]
    await hold(auditPath,refresh,async()=>{
      const pending=await audit.getByText(/加载中|读取中|正在读取|正在刷新/).count()
      if(!pending) problems.push('独立审计读取仍在途时没有加载反馈')
      observed.showsLoading=Boolean(pending)
      assert.equal(await table(audit).count(),0)
      await snapshot('真实审计刷新仍在途时的显示')
    })
    for(const code of [500,403]){
      await controlled(auditPath,{status:code,json:{code:'qa_audit_status'}},refresh,async()=>{
        await audit.getByRole('alert').filter({hasText:statusFor(code)}).waitFor()
        const rowCount=await table(audit).count()
        observed.errors.push({status:code,rowCount})
        if(rowCount) problems.push('审计返回 '+code+' 后仍列出此前读取的审计数据')
        await snapshot('审计实际 '+code+' 提示与可见行')
      })
      const recovered=await body(await actionResponse(auditPath,()=>button('重试',audit).click()))
      assert.deepEqual(recovered.events.map(event=>event.id),before)
      await auditMatches(recovered.events)
      assert.equal(new Set(recovered.events.map(event=>event.id)).size,recovered.events.length)
      await snapshot('重试恢复同一持久审计事件且没有重复制品')
    }
    return review(observed,problems)
  }})
  await check({id:'AC-SYS-005-01',scope:'full',title:'实际运行日志、真实审计事件以及带服务游标的下一页',run:async()=>{
    const initial=await read('/api/permissions?sessionId=main')
    try {
      for(let index=0;index<52;index++){
        const result=await page.request.post(baseURL+'/api/permissions',{
          data:{sessionId:'main',approval:index%2===0?'ask':'never'},
        })
        assert.equal(result.status(),200)
      }
    } finally {
      const restored=await page.request.post(baseURL+'/api/permissions',{
        data:{sessionId:'main',approval:initial.approval},
      })
      assert.equal(restored.status(),200)
    }
    await enter('安全与备份')
    const first=await body(await actionResponse(auditPath,()=>button('刷新',audit).click()))
    assert.equal(first.events.length,50)
    assert.equal(first.nextBefore,first.events.at(-1).id)
    assert(first.events.every(event=>event.type==='permission.changed' && event.sessionId==='main'))
    await auditMatches(first.events)
    await snapshot('原生持久审计页的五十条实际策略记录')
    const more=audit.getByRole('button',{name:/加载更早|更早/})
    const nextResponse=await actionResponse(auditPath,()=>more.click())
    assert.equal(new URL(nextResponse.url()).searchParams.get('before'),String(first.nextBefore))
    const next=await body(nextResponse)
    assert(next.events.length>0 && next.events.every(event=>event.id<first.nextBefore))
    const all=[...first.events,...next.events]
    assert.equal(new Set(all.map(event=>event.id)).size,all.length)
    await auditMatches(all)
    await snapshot('通过界面的实际审计游标加载更早记录且无重复')
    await enter('运维与安装')
    const secretMarker='qa-only-log-redaction-marker'
    await read('/api/system/info?token='+secretMarker)
    const logResponse=await actionResponse(logsPath,()=>button('刷新日志').click())
    const records=await body(logResponse)
    assert(!JSON.stringify(records.entries).includes(secretMarker),'the actual logs must not emit the controlled token marker')
    const entry=records.entries.find(item=>item.method==='GET' && item.path==='/api/system/info')
    assert(entry,'the meaningfully identified system information read must be present')
    await logs.getByText('GET /api/system/info',{exact:true}).first().waitFor()
    await snapshot('实际运维页面读取本机请求记录')
    return {firstIds:first.events.map(i=>i.id),olderIds:next.events.map(i=>i.id),
      runtimeLogId:entry.id,redacted:true}
  }})
  await check({id:'AC-SYS-003-02',scope:'full',title:'健康与运行日志边界提示、服务端 500/403 与重试实际状态',run:async()=>{
    await enter('运维与安装')
    const actual=await read(runtimePath)
    assert.equal((await read(healthPath)).ready,true)
    const refresh=()=>button('刷新运行状态',runtime).click()
    const refreshLogs=()=>button('刷新日志').click()
    const observed={empty:{},runtimeErrors:[],healthErrors:[],logErrors:[]}
    await hold(runtimePath,refresh,async()=>{
      await runtime.getByRole('status').filter({hasText:'正在读取运行时状态'}).waitFor()
      assert.equal(await runtime.getByText(/活动任务 \d+/).count(),0)
      await snapshot('真实运行时 GET 在途出现有界加载提示')
    })
    await controlled(runtimePath,{status:200,json:{}},refresh,async()=>{
      const issue=runtime.getByRole('alert').filter({hasText:'服务未返回有效运行时状态'})
      await issue.waitFor()
      observed.empty.runtime=await issue.innerText()
      assert.equal(await runtime.getByText(/运行时\s+正常/).count(),0)
      await snapshot('运行时缺少服务端数据时的面板状态')
    })
    for(const code of [500,403]){
      await controlled(runtimePath,{status:code,json:{code:'qa_runtime_status'}},refresh,async()=>{
        const issue=runtime.getByRole('alert').filter({hasText:statusFor(code)})
        await issue.waitFor()
        observed.runtimeErrors.push({status:code,text:await issue.innerText()})
        assert.equal(await runtime.getByText(/运行时\s+正常/).count(),0)
        await snapshot('运行时真实 HTTP '+code+' 的可见状态')
      })
      await body(await actionResponse(runtimePath,refresh))
      await runtime.getByText('活动任务 '+actual.activeTasks,{exact:true}).waitFor()
      await runtime.getByText('健康检查通过',{exact:true}).waitFor()
      await snapshot('重试后核对实际健康和活动任务数量')
    }
    await hold(healthPath,refresh,async()=>{
      await runtime.getByText('健康状态读取中',{exact:true}).waitFor()
      assert.equal(await runtime.getByText('健康检查通过',{exact:true}).count(),0)
      await snapshot('独立健康状态请求在途时不会提前报告通过')
    })
    for(const status of [200,500,403]){
      const reply={status,json:status===200?{}:{code:'qa_health_status'}}
      await controlled(healthPath,reply,refresh,async()=>{
        const issue=runtime.getByText(/健康状态读取失败/)
        await issue.waitFor()
        const text=await issue.innerText()
        assert.match(text,status===200?/服务未返回有效健康状态/:statusFor(status))
        assert.equal(await runtime.getByText('健康检查通过',{exact:true}).count(),0)
        observed.healthErrors.push({status,text})
        await snapshot('健康状态 '+status+' 提示与缺失的通过状态')
      })
      const response=await body(await actionResponse(healthPath,refresh))
      assert.equal(response.ready,true)
      await runtime.getByText('健康检查通过',{exact:true}).waitFor()
      await snapshot('用户重试后读取真实健康端点')
    }
    await controlled(logsPath,{status:200,json:{entries:[]}},refreshLogs,async()=>{
      await logs.getByText('暂无运行日志',{exact:true}).waitFor()
      observed.empty.logs=true
      await snapshot('真实空日志响应只显示可读空态')
    })
    await hold(logsPath,refreshLogs,async()=>{
      const pending=logs.getByRole('status').filter({hasText:'正在读取运行日志'})
      await pending.waitFor()
      assert.equal(await table(logs).count(),0)
      observed.logsShowsLoading=true
      await snapshot('真实运行日志请求在途时的屏幕')
    })
    for(const code of [500,403]){
      await controlled(logsPath,{status:code,json:{code:'qa_log_status'}},refreshLogs,async()=>{
        await logs.getByText(new RegExp('运行日志读取失败.*'+code)).waitFor()
        assert.equal(await table(logs).count(),0)
        observed.logErrors.push(code)
        await snapshot('日志 '+code+' 状态不显示虚假行')
      })
      const back=await body(await actionResponse(logsPath,refreshLogs))
      assert(back.entries.length>0)
      assert.equal(new Set(back.entries.map(entry=>entry.id)).size,back.entries.length)
      const entry=back.entries.find(item=>item.method && item.path)
      assert(entry,'recovering must return an actual request from the process')
      await logs.getByText(entry.method+' '+entry.path,{exact:true}).first().waitFor()
      await snapshot('重试后从实际日志读取本机服务请求记录')
    }
    return observed
  }})
  await check({id:'AC-SET-002-02',scope:'full',title:'设置中的子会话变更只保存到当前作用域，读失败后从同一作用域恢复',run:async()=>{
    const path='/api/permissions'
    const scopedPath=session=>path+'?sessionId='+encodeURIComponent(session)
    const parent=await read(scopedPath('main'))
    const sessionResponse=await page.request.post(baseURL+'/api/sessions',{
      data:{title:'独立权限边界验收',parentId:'main',draft:false},
    })
    const created=await body(sessionResponse,201)
    const session=created.session.id
    const seeded=await page.request.post(baseURL+path,{data:{sessionId:session,approval:'ask'}})
    assert.equal(seeded.status(),200)
    await enter('模型与权限')
    const scope=card('权限·沙盒·审批')
    const field=scope.getByLabel('作用会话')
    const approval=scope.getByLabel('操作审批')
    const focusedLoad=()=>field.evaluate(input=>input.blur())
    const sameRead=res=>request(path)(res) && new URL(res.url()).searchParams.get('sessionId')===session
    const selectScope=async()=>{
      await field.fill(session)
      const [response]=await Promise.all([page.waitForResponse(sameRead),focusedLoad()])
      return response
    }
    const active=await body(await selectScope())
    assert.equal(active.sessionId,session)
    assert.equal(active.approval,'ask')
    await page.waitForFunction(()=>[...document.querySelectorAll('select')].some(el=>el.value==='ask' && !el.disabled))
    const write=await actionResponse(path,()=>approval.selectOption('never'),'POST')
    const result=await body(write)
    const parentAfter=await read(scopedPath('main'))
    const childAfter=await read(scopedPath(session))
    await page.getByText('权限策略已保存',{exact:true}).waitFor()
    await snapshot('从实际子会话控件提交收紧审批策略')
    const observed={session,write:write.request().postDataJSON(),responseScope:result.sessionId,
      parentBefore:parent.approval,parentAfter:parentAfter.approval,childAfter:childAfter.approval}
    const problems=[]
    if(observed.write.sessionId!==session || result.sessionId!==session)
      problems.push('设置控件选择子会话但保存请求使用了另一作用域')
    if(parentAfter.approval!==parent.approval) problems.push('修改子会话的界面操作意外变更了主会话')
    if(childAfter.approval!=='never') problems.push('原目标子会话的禁止工具调用策略未持久化')
    if(parentAfter.approval!==parent.approval){
      const restoredParent=await page.request.post(baseURL+path,{data:{sessionId:'main',approval:parent.approval}})
      assert.equal(restoredParent.status(),200)
    }
    await hold(path,()=>button('刷新状态').click(),async()=>{
      await loading.waitFor()
      assert.equal(await approval.count(),0)
      await snapshot('全局读取权限策略仍在途时不展示旧权限控件')
    })
    await loading.waitFor({state:'hidden'})
    for(const code of [200,500,403]){
      // Each retry finishes while the child scope remains selected. Move back
      // through the UI to the real parent policy before requesting the child
      // again, so the scope blur performs a new GET instead of duplicating one.
      let currentParent
      if((await field.inputValue()).trim()!=='main'){
        const parentRead=page.waitForResponse(res=>request(path)(res)&&new URL(res.url()).searchParams.get('sessionId')==='main')
        await field.fill('main')
        await focusedLoad()
        currentParent=await body(await parentRead)
      }else{
        // The global refresh above already returned the UI to its real main
        // scope. Verify that persisted state directly instead of waiting for
        // an onBlur request the product correctly suppresses for same-scope.
        currentParent=await read(scopedPath('main'))
      }
      assert.equal(currentParent.sessionId,'main')
      assert.equal(currentParent.approval,parent.approval)
      await page.waitForFunction(expected=>{
        const label=[...document.querySelectorAll('label')].find(el=>el.textContent.includes('操作审批'))
        const select=label?.querySelector('select')
        return select?.value===expected&&!select.disabled
      },parent.approval)
      const match=url=>url.pathname===path && url.searchParams.get('sessionId')===session
      const failure=route=>route.fulfill({status:code,json:code===200?{}:{code:'qa_scoped_permission_status'}})
      await page.route(match,failure)
      try {
        const failed=await selectScope()
        assert.equal(failed.status(),code)
        await scope.getByRole('alert').filter({hasText:code===200?/服务未返回有效权限策略/:statusFor(code)}).waitFor()
        assert.equal(await approval.isDisabled(),true)
        assert.equal(await approval.inputValue(),'')
        assert.equal(await page.getByText('权限策略已保存',{exact:true}).count(),0,'不得展示上一作用域的成功提示')
        await snapshot('子会话权限读取 '+code+' 时无法更改旧策略')
      } finally { await page.unroute(match,failure) }
      const retry=scope.getByRole('button',{name:'重试读取权限'})
      const [response]=await Promise.all([page.waitForResponse(sameRead),retry.click()])
      const restored=await body(response)
      assert.equal(restored.sessionId,session)
      assert.equal(restored.approval,(await read(scopedPath(session))).approval)
      await scope.getByRole('alert').waitFor({state:'hidden'})
      assert.equal(await approval.inputValue(),'never')
      assert.equal(await approval.isDisabled(),false)
      await snapshot('子会话重试从原来作用域回读实际策略')
    }
    return review(observed,problems)
  }})
}
