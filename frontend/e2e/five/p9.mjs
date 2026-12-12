import assert from 'node:assert/strict'

export async function run({page,context,check,snapshot}) {
  const nav=page.getByRole('button',{name:'工具与能力',exact:true})
  const open=async()=>{const existing=page.getByRole('dialog');if(await existing.count()){const cancel=existing.getByRole('button',{name:'取消'});if(await cancel.count())await cancel.click();else{const close=existing.getByRole('button',{name:'关闭'});if(await close.count())await close.click()}}await nav.click();await page.getByRole('heading',{name:'能力清单'}).waitFor();await page.waitForFunction(()=>{const grid=document.querySelector('.capability-grid');return !!grid&&!grid.innerText.includes('正在读取本机能力清单…')})}
  const cards=page.locator('.capability-row')
  const findCapability=async id=>{await page.getByLabel('搜索能力').fill(id);await page.getByRole('button',{name:'搜索',exact:true}).click();await page.waitForFunction(()=>!document.querySelector('.capability-grid')?.innerText.includes('正在读取本机能力清单…'));const row=cards.filter({has:page.locator('.capability-id').filter({hasText:id})});await row.waitFor();return row}
  await nav.waitFor()
  await check({id:'AC-TOOL-001-01',scope:'full',title:'同一注册能力完成启停、实际审批执行并出现在持久审计中',run:async()=>{
    await open();const entries=await cards.count();assert.ok(entries>0,'server capability registry must load real entries')
    const row=page.locator('.system-card-wide').filter({has:page.getByRole('heading',{name:/MCP 接入/})}).locator('.capability-row').filter({hasText:'Acceptance echo'})
    await row.waitFor();await row.getByRole('button',{name:'检查连接'}).click();await page.getByRole('status').filter({hasText:'连接检查已完成'}).waitFor()
    await row.getByRole('button',{name:'Acceptance echo启用'}).click();await page.getByRole('status').filter({hasText:'MCP 服务已启用'}).waitFor()
    const enabled=await page.evaluate(async()=>fetch('/api/capabilities/mcp').then(r=>r.json()));assert.equal(enabled.servers.find(s=>s.id==='acceptance-echo')?.enabled,true,'MCP enabled state must persist on API')
    await row.getByRole('button',{name:'Acceptance echo停用'}).click();await page.getByRole('status').filter({hasText:'MCP 服务已停用'}).waitFor()
    const disabled=await page.evaluate(async()=>fetch('/api/capabilities/mcp').then(r=>r.json()));assert.equal(disabled.servers.find(s=>s.id==='acceptance-echo')?.enabled,false,'MCP disabled state must persist on API')
    await row.getByRole('button',{name:'Acceptance echo启用'}).click();await page.getByRole('status').filter({hasText:'MCP 服务已启用'}).waitFor()
    const capabilityId='mcp.acceptance-echo.echo';const echo=await findCapability(capabilityId);await echo.getByRole('button',{name:'运行'}).click()
    const dialog=page.getByRole('dialog');await dialog.getByLabel('参数（JSON 对象）').fill('{"message":"registry-audit-link"}')
    const runResponse=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/capabilities/'+capabilityId+'/run')
    await dialog.getByRole('button',{name:'提交执行'}).click();const runResult=await runResponse;assert.equal(runResult.status(),202)
    const pending=await runResult.json();assert.ok(pending.approvalId,'capability run must return its real approval ID')
    const approvalRow=page.locator('.approval-card').filter({hasText:capabilityId});await approvalRow.waitFor()
    const approvalState=await page.evaluate(async id=>fetch('/api/approvals?sessionId=main').then(r=>r.json()).then(r=>r.approvals?.find(a=>a.id===id)),pending.approvalId)
    assert.equal(approvalState?.tool,capabilityId,'approval must retain the exact registered capability ID');assert.equal(approvalState?.status,'pending')
    const approvalResponse=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/approvals/'+pending.approvalId)
    await approvalRow.getByRole('button',{name:'仅本次允许'}).click();const approved=await approvalResponse;assert.equal(approved.status(),200)
    const resolved=await approved.json();assert.equal(resolved.status,'approved');assert.match(resolved.result,/echo:registry-audit-link/)
    const receipt=await page.evaluate(async id=>fetch('/api/approvals/'+encodeURIComponent(id)+'?sessionId=main').then(r=>r.json()),pending.approvalId)
    assert.equal(receipt.approval?.id,pending.approvalId,'durable receipt must be addressable by the exact run approval ID')
    assert.equal(receipt.approval?.tool,capabilityId,'durable approval must retain the exact capability ID')
    assert.equal(receipt.approval?.status,'approved')
    assert.match(receipt.approval?.result,/echo:registry-audit-link/)
    const audit=await page.evaluate(async()=>fetch('/api/system/audit?limit=100').then(r=>r.json()))
    const linked=audit.events?.find(event=>event.type==='approval.resolved'&&event.tool===capabilityId&&event.sessionId==='main'&&event.result==='allow_once')
    assert.ok(linked,'persisted approval audit must record the allowed decision for this exact capability and session')
    assert.equal(await page.evaluate(async()=>fetch('/api/capabilities/mcp').then(r=>r.json()).then(r=>r.servers.find(s=>s.id==='acceptance-echo')?.enabled)),true)
    await snapshot('P9同一注册能力审批执行和持久审计关联')
    return {entries,name:'Acceptance echo',capabilityId,serverStatePersisted:true,approvalId:pending.approvalId,approvalTool:approvalState.tool,receiptId:receipt.approval.id,receiptStatus:receipt.approval.status,approvedResult:resolved.result,auditEventId:linked.id,auditType:linked.type,auditTool:linked.tool,auditSessionId:linked.sessionId,auditDecision:linked.result,nativeEvidence:'TestIntegrationP9RealMCPStdioDiscoveryPermissionsAndApprovedExecution; TestIntegrationP9CatalogDiscoversSkillsRespectsScopeAndPersistsEnablement'}
  }})
  await check({id:'AC-TOOL-001-02',scope:'full',title:'工具运行时空、加载、服务错误及权限不足均可见，重试和返回不产生重复副作用',run:async()=>{
    await open()
    const toolbar=page.locator('.capability-toolbar')
    const registry=page.locator('.system-card-wide').filter({has:page.getByRole('heading',{name:'能力清单'})})
    const catalogPath='/api/capabilities'
    const isCatalog=url=>url.pathname===catalogPath
    const getApprovals=async()=>page.evaluate(async()=>fetch('/api/approvals?sessionId=main',{cache:'no-store'}).then(r=>r.json()).then(r=>r.approvals??[]))
    const getPolicy=async()=>page.evaluate(async()=>fetch('/api/permissions?sessionId=main',{cache:'no-store'}).then(r=>r.json()))

    const missing='acceptance-no-such-capability-'+Date.now()
    await toolbar.getByLabel('搜索能力').fill(missing)
    const emptyResponse=page.waitForResponse(response=>isCatalog(new URL(response.url()))&&response.request().method()==='GET'&&response.status()===200)
    await Promise.all([emptyResponse,toolbar.getByRole('button',{name:'搜索',exact:true}).click()])
    await registry.getByText('服务端没有返回此类型的能力。',{exact:true}).waitFor()
    const emptyBody=await emptyResponse.then(response=>response.json())
    assert.equal((emptyBody.capabilities??[]).length,0,'an unmatched ID must be returned as genuinely empty by the catalog API')
    assert.equal(await registry.locator('.capability-row').count(),0,'empty results must not retain stale tool rows')
    const emptyApprovals=await getApprovals()
    await snapshot('P9搜索真实空能力目录且无旧条目')

    const restoredCatalog=page.waitForResponse(response=>isCatalog(new URL(response.url()))&&response.request().method()==='GET'&&!new URL(response.url()).search&&response.status()===200)
    await Promise.all([restoredCatalog,toolbar.getByRole('button',{name:'清除搜索',exact:true}).click()])
    await registry.locator('.capability-row').first().waitFor()
    let releaseLoad
    const held=new Promise(resolve=>{releaseLoad=resolve})
    const holdCatalog=async route=>{await held;await route.continue()}
    await page.route(isCatalog,holdCatalog)
    const loadingResponse=page.waitForResponse(response=>isCatalog(new URL(response.url()))&&response.request().method()==='GET'&&response.status()===200)
    try {
      await page.getByRole('button',{name:'刷新',exact:true}).click()
      await registry.getByText('正在读取本机能力清单…',{exact:true}).waitFor()
      assert.equal(await registry.locator('.capability-row').count(),0,'while loading, stale rows must be cleared')
      assert.equal(await registry.getByText('服务端没有返回此类型的能力。',{exact:true}).count(),0,'loading must not be presented as an empty result')
      await snapshot('P9目录请求在途时显示加载状态')
    } finally {
      releaseLoad()
      try { await loadingResponse } finally { await page.unroute(isCatalog,holdCatalog) }
      await registry.getByText('正在读取本机能力清单…',{exact:true}).waitFor({state:'hidden'})
    }

    const failedReads=[]
    for(const status of [500,403]) {
      const failCatalog=route=>route.fulfill({status,contentType:'application/json',body:JSON.stringify({error:status===403?'permission_denied':'temporary_failure'})})
      await page.route(isCatalog,failCatalog)
      try {
        const failed=page.waitForResponse(response=>isCatalog(new URL(response.url()))&&response.request().method()==='GET'&&response.status()===status)
        await Promise.all([failed,page.getByRole('button',{name:'刷新',exact:true}).click()])
        const alert=page.locator('.system-alert[role="alert"]')
        await alert.getByRole('button',{name:'重试',exact:true}).waitFor()
        await registry.getByText('能力目录读取失败；重试以读取服务端状态。',{exact:true}).waitFor()
        assert.equal(await registry.locator('.capability-row').count(),0,'failed refresh must not leave stale or fabricated rows')
        const afterFailure=await getApprovals()
        assert.deepEqual(afterFailure.map(item=>[item.id,item.status]),emptyApprovals.map(item=>[item.id,item.status]),'catalog read errors must not create, mutate, or duplicate approvals')
        failedReads.push({status,visibleError:true,rows:0,approvalCount:afterFailure.length})
        await snapshot(`P9能力目录读取 ${status} 时显示失败而不残留数据`)
      } finally { await page.unroute(isCatalog,failCatalog) }
      const recovered=page.waitForResponse(response=>isCatalog(new URL(response.url()))&&response.request().method()==='GET'&&response.status()===200)
      const [response]=await Promise.all([recovered,page.locator('.system-alert[role="alert"]').getByRole('button',{name:'重试',exact:true}).click()])
      const catalog=await response.json()
      await registry.getByText('能力目录读取失败；重试以读取服务端状态。',{exact:true}).waitFor({state:'hidden'})
      await registry.locator('.capability-row').first().waitFor({state:'visible'})
      const realRows=await registry.locator('.capability-row').count()
      const ids=await registry.locator('.capability-id').allTextContents()
      assert.deepEqual([...ids].sort(),catalog.capabilities.map(item=>item.id).sort(),'retry rows must match the successful GET')
      assert.equal(new Set(ids).size,ids.length,'a real retry must not duplicate registry IDs')
      assert.ok(realRows>0,'retry must restore actual server capabilities')
      await snapshot(`P9目录 ${status} 失败后点击重试并恢复真实数据`)
    }

    const capabilityId='mcp.acceptance-echo.echo'
    let echo=await findCapability(capabilityId)
    const beforeDeny=await getApprovals()
    const priorIds=new Set(beforeDeny.map(item=>item.id))
    const auditBefore=await page.evaluate(async()=>fetch('/api/system/audit?limit=100',{cache:'no-store'}).then(r=>r.json()))
    const priorAllowEvents=(auditBefore.events??[]).filter(event=>event.type==='approval.resolved'&&event.tool===capabilityId&&event.sessionId==='main'&&event.result==='allow_once').length
    const settings=page.getByRole('button',{name:'设置与系统',exact:true})
    await settings.click()
    await page.getByRole('button',{name:'模型与权限',exact:true}).click()
    const approvalPolicy=page.getByLabel('操作审批')
    await approvalPolicy.selectOption('never')
    await page.getByRole('status').filter({hasText:'权限策略已保存'}).waitFor()
    assert.equal((await getPolicy()).approval,'never','the denial must use a persisted server-side policy')
    await nav.click()
    await page.getByRole('heading',{name:'能力清单'}).waitFor()
    echo=await findCapability(capabilityId)
    const deniedMarker='tool-boundary-denied-'+Date.now()
    await echo.getByRole('button',{name:'运行'}).click()
    const deniedDialog=page.getByRole('dialog')
    await deniedDialog.getByLabel('参数（JSON 对象）').fill(JSON.stringify({message:deniedMarker}))
    const deniedResponsePromise=page.waitForResponse(response=>response.request().method()==='POST'&&new URL(response.url()).pathname==='/api/capabilities/'+capabilityId+'/run')
    await deniedDialog.getByRole('button',{name:'提交执行'}).click()
    const deniedResponse=await deniedResponsePromise
    assert.equal(deniedResponse.status(),403,'the real API must reject execution under the persisted never-approve policy')
    await page.locator('.system-alert[role="alert"]').waitFor()
    const deniedApprovals=await getApprovals()
    assert.equal(deniedApprovals.filter(item=>item.tool===capabilityId&&!priorIds.has(item.id)).length,0,'a denied run must not create an approval')
    await snapshot('P9服务端权限拒绝真实能力执行且没有审批副作用')
    await deniedDialog.getByRole('button',{name:'取消'}).click()

    await settings.click()
    await page.getByRole('button',{name:'模型与权限',exact:true}).click()
    await page.getByLabel('操作审批').selectOption('ask')
    await page.getByRole('status').filter({hasText:'权限策略已保存'}).waitFor()
    assert.equal((await getPolicy()).approval,'ask','restore the initial approval policy before retry')
    await nav.click()
    await page.getByRole('heading',{name:'能力清单'}).waitFor()
    echo=await findCapability(capabilityId)
    const acceptedMarker='tool-boundary-approved-'+Date.now()
    await echo.getByRole('button',{name:'运行'}).click()
    const runDialog=page.getByRole('dialog')
    await runDialog.getByLabel('参数（JSON 对象）').fill(JSON.stringify({message:acceptedMarker}))
    const runResponsePromise=page.waitForResponse(response=>response.request().method()==='POST'&&new URL(response.url()).pathname==='/api/capabilities/'+capabilityId+'/run')
    await runDialog.getByRole('button',{name:'提交执行'}).click()
    const runResponse=await runResponsePromise
    assert.equal(runResponse.status(),202)
    const queued=await runResponse.json()
    assert.ok(queued.approvalId,'the recovered run must return its real approval ID')
    const approvalRow=page.locator('.approval-card').filter({hasText:acceptedMarker})
    await approvalRow.waitFor()
    const created=await getApprovals()
    assert.equal(created.filter(item=>item.id===queued.approvalId&&item.tool===capabilityId&&item.status==='pending').length,1,'retry should create exactly one real pending approval')
    const resolvedPromise=page.waitForResponse(response=>response.request().method()==='POST'&&new URL(response.url()).pathname==='/api/approvals/'+queued.approvalId)
    await approvalRow.getByRole('button',{name:'仅本次允许',exact:true}).click()
    const resolved=await resolvedPromise
    assert.equal(resolved.status(),200)
    const result=await resolved.json()
    assert.equal(result.status,'approved')
    assert.match(result.result,new RegExp('echo:'+acceptedMarker))
    const receipt=await page.evaluate(async id=>fetch('/api/approvals/'+encodeURIComponent(id)+'?sessionId=main',{cache:'no-store'}).then(r=>r.json()),queued.approvalId)
    assert.equal(receipt.approval?.status,'approved')
    assert.equal(receipt.approval?.tool,capabilityId)
    assert.match(receipt.approval?.result,new RegExp('echo:'+acceptedMarker))
    const audit=await page.evaluate(async()=>fetch('/api/system/audit?limit=100',{cache:'no-store'}).then(r=>r.json()))
    const approvedEvents=(audit.events??[]).filter(event=>event.type==='approval.resolved'&&event.tool===capabilityId&&event.sessionId==='main'&&event.result==='allow_once')
    assert.equal(approvedEvents.length,priorAllowEvents+1,'the retried execution must add exactly one durable approval audit')
    assert.equal((await getApprovals()).filter(item=>item.id===queued.approvalId).length,1,'the final receipt must remain a single durable row')
    await snapshot('P9权限恢复后重试一次且持久回执与审计均唯一')
    return {empty:{query:missing,rows:0},loading:{visible:true,staleRows:0},failedReads,denied:{status:deniedResponse.status(),newApprovals:0,policy:'never'},retry:{status:runResponse.status(),approvalId:queued.approvalId,receiptStatus:receipt.approval.status,receiptTool:receipt.approval.tool,result:result.result,approvalRows:1,auditEvents:approvedEvents.length},policyRestored:'ask'}
  }})
  await check({id:'AC-TOOL-002-01',scope:'full',title:'权限与待审批面板按当前会话显示服务端状态',run:async()=>{
    await open();await page.getByRole('heading',{name:/待审批/}).waitFor();await page.getByRole('button',{name:'刷新能力目录'}).click();await page.waitForFunction(()=>!document.querySelector('.capability-grid')?.innerText.includes('正在读取本机能力清单…'))
    const mcp=page.locator('.system-card-wide').filter({has:page.getByRole('heading',{name:/MCP 接入/})})
    const fixture=mcp.locator('.capability-row').filter({hasText:'Acceptance echo'})
    await fixture.waitFor();await fixture.getByRole('button',{name:'检查连接'}).click();await page.getByRole('status').filter({hasText:'连接检查已完成'}).waitFor()
    if(await fixture.getByRole('button',{name:'Acceptance echo启用'}).count()){await fixture.getByRole('button',{name:'Acceptance echo启用'}).click();await page.getByRole('status').filter({hasText:'MCP 服务已启用'}).waitFor()}
    await page.getByRole('button',{name:'刷新能力目录'}).click();await page.waitForFunction(()=>!document.querySelector('.capability-grid')?.innerText.includes('正在读取本机能力清单…'))
    const echo=await findCapability('mcp.acceptance-echo.echo')
    await echo.getByRole('button',{name:'运行'}).click();const dialog=page.getByRole('dialog');await dialog.getByLabel('参数（JSON 对象）').fill('{"message":"browser-approval"}');await dialog.getByRole('button',{name:'提交执行'}).click()
    await page.getByText('操作已提交审批').waitFor();const approval=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname.startsWith('/api/approvals/'));await page.getByRole('button',{name:'仅本次允许'}).click();const approvalResponse=await approval;assert.equal(approvalResponse.status(),200);const resolved=await approvalResponse.json();assert.equal(resolved.status,'approved');assert.match(resolved.result,/echo:browser-approval/);await page.getByText('echo:browser-approval').waitFor();await snapshot('P9真实MCP审批执行与结果')
    const audit=await page.evaluate(async()=>fetch('/api/system/audit?limit=50').then(r=>r.json()));const events=audit.events??[];assert.ok(events.length>0,'server audit must return actual events')
    const body=await page.locator('.system-grid').innerText();assert.match(body,/待审批[\s\S]+当前会话没有待处理审批|仅本次允许|拒绝/)
    return {session:await page.getByLabel('作用会话').inputValue(),approvalExecuted:true,result:'echo:browser-approval',auditEvents:events.length,auditTypes:[...new Set(events.map(e=>e.type))].slice(0,10),nativeEvidence:'TestIntegrationP9RealMCPStdioDiscoveryPermissionsAndApprovedExecution; core/native-smoke.json (real MCP init/list/call and approval)'}
  }})
  await check({id:'AC-TOOL-002-02',scope:'full',title:'审批读取失败可见、可恢复且不显示虚假待审批项',run:async()=>{
    await open();await context.setOffline(true);try{await page.getByRole('button',{name:'刷新',exact:true}).click();await page.locator('.system-alert[role="alert"]').waitFor();await snapshot('P9审批读取失败提示')}finally{await context.setOffline(false)}await page.getByRole('button',{name:'刷新',exact:true}).click();await page.getByLabel('作用会话').fill('main');await page.getByRole('heading',{name:/待审批/}).waitFor()
  }})
  await check({id:'AC-TOOL-003-01',scope:'full',title:'扫描已安装 Skill、启用服务端状态并读取真实 L3 内容',run:async()=>{
    await open();const id='skill.acceptance-note';const row=await findCapability(id);assert.match(await row.innerText(),/已停用/);assert.equal(await row.locator('.toggle').isDisabled(),false);await row.getByRole('button',{name:'Acceptance note启用'}).click();await page.getByRole('status').filter({hasText:'Acceptance note 已启用'}).waitFor();const detail=await page.evaluate(async id=>fetch('/api/capabilities/'+encodeURIComponent(id)).then(r=>r.json()),id);assert.equal(detail.capability.enabled,true);assert.equal(detail.capability.available,true);assert.match(detail.capability.content,/harmless local documentation sample/);await row.getByRole('button',{name:'详情'}).click();const dialog=page.getByRole('dialog');await dialog.getByText(/harmless local documentation sample/).waitFor();await snapshot('P9真实 Skill 扫描启用及 L3 内容');await dialog.getByRole('button',{name:'关闭'}).click();return {id,enabled:detail.capability.enabled,version:detail.capability.version,content:detail.capability.content}
  }})
  await check({id:'AC-TOOL-003-02',scope:'full',title:'缺失 SKILL.md 的安装项显示原因并禁止启用与运行',run:async()=>{
    await open();const id='skill.unavailable-note';const row=await findCapability(id);assert.match(await row.innerText(),/不可用/);assert.match(await row.innerText(),/SKILL\.md/);assert.equal(await row.locator('.toggle').isDisabled(),true);assert.equal(await row.getByRole('button',{name:'运行'}).count(),0);const detail=await page.evaluate(async id=>fetch('/api/capabilities/'+encodeURIComponent(id)).then(r=>r.json()),id);assert.equal(detail.capability.available,false);assert.ok(detail.capability.reason);await snapshot('P9 Skill 缺失文件禁用原因');return {id,available:detail.capability.available,reason:detail.capability.reason,runButtons:0}
  }})
  await check({id:'AC-TOOL-005-01',scope:'full',title:'CLI 白名单只呈现已注册并由服务端控制的项目',run:async()=>{
    await open();const capabilityId='cli_local_version_probe';let row=await findCapability(capabilityId);assert.match(await row.innerText(),/已停用/,'locally registered CLI starts disabled');const toggle=row.locator('.toggle');assert.equal(await toggle.isDisabled(),false,'real native version command is registered and available');await toggle.click();await page.getByRole('status').filter({hasText:/已启用/}).waitFor();let registry=await page.evaluate(async()=>fetch('/api/capabilities?kind=cli').then(r=>r.json()));for(let i=0;i<20&&!registry.capabilities?.some(c=>c.id===capabilityId);i++){if(!registry.nextCursor)break;registry=await page.evaluate(async cursor=>fetch('/api/capabilities?kind=cli&cursor='+encodeURIComponent(cursor)).then(r=>r.json()),registry.nextCursor)}let registered=registry.capabilities?.find(c=>c.id===capabilityId);assert.equal(registered?.enabled,true);assert.equal(registered?.available,true);await snapshot('P9真实CLI注册并由服务端启用');
    const settings=page.getByRole('button',{name:'设置与系统',exact:true});await settings.click();await page.getByRole('button',{name:'模型与权限',exact:true}).click();const sandbox=page.getByLabel('文件与命令沙盒');page.once('dialog',dialog=>dialog.accept());await sandbox.selectOption('danger-full-access');await page.getByRole('status').filter({hasText:'权限策略已保存'}).waitFor();await page.getByLabel('操作审批').selectOption('ask');await page.getByRole('status').filter({hasText:'权限策略已保存'}).waitFor();const permission=await page.evaluate(async()=>fetch('/api/permissions?sessionId=main').then(r=>r.json()));assert.equal(permission.sandbox,'danger-full-access');assert.equal(permission.approval,'ask');
    await nav.click();await page.getByRole('heading',{name:'能力清单'}).waitFor();row=cards.filter({has:page.locator('.capability-id').filter({hasText:capabilityId})});await row.waitFor();await row.getByRole('button',{name:'运行'}).click();await page.getByRole('dialog').getByLabel('参数（JSON 对象）').fill('{}');await page.getByRole('dialog').getByRole('button',{name:'提交执行'}).click();await page.getByText('操作已提交审批').waitFor();const pending=await page.evaluate(async()=>fetch('/api/approvals?sessionId=main').then(r=>r.json()));const approval=(pending.approvals??[]).find(a=>a.tool===capabilityId&&a.status==='pending');assert.ok(approval,'CLI execution must create a real pending approval');assert.match(approval.args,/_simoCapabilityBinding/,'registered fixed CLI inputs must receive the server binding marker');await page.getByRole('button',{name:'仅本次允许'}).click();await page.getByText(/^simo\s+\S+$/).waitFor();const info=await page.evaluate(async()=>fetch('/api/system/info').then(r=>r.json()));const result=await page.locator('.result-card pre').innerText();assert.equal(result.trim(),`simo ${info.version}`,'approved subprocess must return actual version command output');const audit=await page.evaluate(async()=>fetch('/api/system/audit?limit=100').then(r=>r.json()));const toolEvent=(audit.events??[]).find(e=>e.type==='approval.resolved'&&e.tool===capabilityId&&e.result==='allow_once');assert.ok(toolEvent,'approved CLI decision must appear in the persisted audit log');await snapshot('P9真实CLI逐次审批执行结果和审计');
    const disableRow=cards.filter({has:page.locator('.capability-id').filter({hasText:capabilityId})});await disableRow.getByRole('button',{name:'SIMO version probe停用'}).click();await page.getByRole('status').filter({hasText:'SIMO version probe 已停用'}).waitFor();const final=await page.evaluate(async()=>fetch('/api/capabilities?kind=cli').then(r=>r.json()));const finalEntry=final.capabilities?.find(c=>c.id===capabilityId);assert.equal(finalEntry?.enabled,false);await settings.click();await page.getByRole('button',{name:'模型与权限',exact:true}).click();await page.getByLabel('文件与命令沙盒').selectOption('workspace-write');await page.getByRole('status').filter({hasText:'权限策略已保存'}).waitFor();return {cliId:capabilityId,initiallyEnabled:false,available:true,persistedEnabled:true,approvalId:approval.id,approvedResult:result.trim(),audit:{type:toolEvent.type,tool:toolEvent.tool,result:toolEvent.result},finalEnabled:finalEntry.enabled,permissionRestored:true}
  }})
  await check({id:'AC-TOOL-005-02',scope:'full',title:'CLI 缺少沙盒权限时由服务端拒绝且不创建审批',run:async()=>{
    await open();const id='cli_local_version_probe';let row=await findCapability(id);assert.equal(await row.locator('.toggle').isDisabled(),false);const enabled=await row.locator('.toggle').getAttribute('aria-pressed');if(enabled==='false'){await row.locator('.toggle').click();await page.getByRole('status').filter({hasText:'SIMO version probe 已启用'}).waitFor()}const settings=page.getByRole('button',{name:'设置与系统',exact:true});await settings.click();await page.getByRole('button',{name:'模型与权限',exact:true}).click();const sandbox=page.getByLabel('文件与命令沙盒');await sandbox.selectOption('workspace-write');await page.getByRole('status').filter({hasText:'权限策略已保存'}).waitFor();await page.getByLabel('操作审批').selectOption('ask');await page.getByRole('status').filter({hasText:'权限策略已保存'}).waitFor();const before=await page.evaluate(async()=>fetch('/api/approvals?sessionId=main').then(r=>r.json()));const prior=new Set((before.approvals??[]).filter(a=>a.status==='pending').map(a=>a.id));await nav.click();await page.getByRole('heading',{name:'能力清单'}).waitFor();row=await findCapability(id);await row.getByRole('button',{name:'运行'}).click();await page.getByRole('dialog').getByLabel('参数（JSON 对象）').fill('{}');const denied=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/capabilities/'+id+'/run');await page.getByRole('dialog').getByRole('button',{name:'提交执行'}).click();const response=await denied;assert.equal(response.status(),403);await page.locator('.system-alert[role="alert"]').waitFor();const approvals=await page.evaluate(async()=>fetch('/api/approvals?sessionId=main').then(r=>r.json()));const newlyPending=(approvals.approvals??[]).filter(a=>a.tool===id&&a.status==='pending'&&!prior.has(a.id));assert.equal(newlyPending.length,0,'denied execution must not create a new approval');await snapshot('P9 CLI 权限不足由服务端拒绝');await page.getByRole('dialog').getByRole('button',{name:'取消'}).click();return {id,status:response.status(),pendingApprovals:newlyPending.length,decision:'denied by workspace-write sandbox'}
  }})
  await check({id:'AC-TOOL-004-01',scope:'full',title:'MCP 从可信配置发现实际服务并通过初始化和工具发现握手',run:async()=>{
    await open();const section=page.locator('.system-card-wide').filter({has:page.getByRole('heading',{name:/MCP 接入/})});const row=section.locator('.capability-row').filter({hasText:'Acceptance echo'});await row.waitFor();assert.match(await row.innerText(),/stdio/);const checkResponse=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/capabilities/mcp/acceptance-echo/check');await row.getByRole('button',{name:'检查连接'}).click();const handshake=await checkResponse;assert.equal(handshake.status(),200);const checked=await handshake.json();assert.equal(checked.server.available,true);assert.equal(checked.server.toolCount,1);const registry=await page.evaluate(async()=>fetch('/api/capabilities/mcp').then(r=>r.json()));const exact=registry.servers.find(s=>s.id==='acceptance-echo');assert.equal(exact?.available,true);assert.equal(exact?.toolCount,1);await snapshot('P9可信 MCP 握手和工具发现');return {id:exact.id,transport:exact.transport,available:exact.available,toolCount:exact.toolCount}
  }})
  await check({id:'AC-TOOL-004-02',scope:'full',title:'MCP 不可用服务保留真实重试并准确维持失败状态',run:async()=>{
    await open();const section=page.locator('.system-card-wide').filter({has:page.getByRole('heading',{name:/MCP 接入/})});const row=section.locator('.capability-row').filter({hasText:'Unavailable acceptance MCP'});await row.waitFor();assert.match(await row.innerText(),/不可用/);const checkButton=row.getByRole('button',{name:'检查连接'});assert.equal(await checkButton.isDisabled(),false,'failed MCP must retain a real retry action');const recheck=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname.endsWith('/check'));await checkButton.click();const response=await recheck;assert.equal(response.status(),200,'connection check should return the server-side failed state');const retry=await response.json();assert.equal(retry.server.available,false);assert.ok(retry.server.reason);await page.getByRole('status').filter({hasText:'连接检查已完成'}).waitFor();const registry=await page.evaluate(async()=>fetch('/api/capabilities/mcp').then(r=>r.json()));const server=registry.servers.find(s=>s.id==='acceptance-unavailable');assert.equal(server?.available,false);assert.equal(server?.enabled,false);await snapshot('P9 MCP 真实连接失败及重试入口');return {id:server.id,available:server.available,enabled:server.enabled,recheckStatus:response.status(),reason:retry.server.reason}
  }})
  await check({id:'AC-TOOL-006-01',scope:'full',title:'对公开网页执行真实抓取并核验返回正文与服务端审计',run:async()=>{
    await open();const id='web_fetch';const item=await findCapability(id);assert.match(await item.innerText(),/已启用/);assert.equal(await item.locator('.toggle').isDisabled(),false);await item.getByRole('button',{name:'详情'}).click();await page.getByRole('dialog').getByText('参数结构').waitFor();await page.getByRole('dialog').getByRole('button',{name:'关闭'}).click();await item.getByRole('button',{name:'运行'}).click();await page.getByRole('dialog').getByLabel('参数（JSON 对象）').fill('{"url":"https://www.iana.org/help/example-domains","max_bytes":2400,"format":"text"}');await page.getByRole('dialog').getByRole('button',{name:'提交执行'}).click();await page.getByText('操作已提交审批').waitFor();const pending=await page.evaluate(async()=>fetch('/api/approvals?sessionId=main').then(r=>r.json()));const approval=(pending.approvals??[]).find(a=>a.tool===id&&a.status==='pending');assert.ok(approval,'public web fetch requires an actual approval');assert.match(approval.args,/iana\.org/);const resolution=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/approvals/'+approval.id);await page.getByRole('button',{name:'仅本次允许'}).click();const response=await resolution;assert.equal(response.status(),200);const resolved=await response.json();assert.match(String(resolved.result),/Example Domains/,'approved fetch result was '+String(resolved.result));assert.equal(JSON.parse(resolved.result).status,200);const result=await page.locator('.result-card pre').innerText();assert.match(result,/Example Domains/);assert.match(result,/www\.iana\.org/i);const fetchAudit=await page.evaluate(async()=>fetch('/api/system/audit?limit=100').then(r=>r.json()));const fetchEvent=(fetchAudit.events??[]).find(e=>e.type==='approval.resolved'&&e.tool==='web_fetch'&&e.result==='allow_once');assert.ok(fetchEvent,'approved public web fetch must be audited');
    const search=await findCapability('web_search');await search.getByRole('button',{name:'运行'}).click();await page.getByRole('dialog').getByLabel('参数（JSON 对象）').fill('{"query":"example.com Example Domain","count":3}');await page.getByRole('dialog').getByRole('button',{name:'提交执行'}).click();const searchPending=await page.evaluate(async()=>fetch('/api/approvals?sessionId=main').then(r=>r.json()));const searchApproval=(searchPending.approvals??[]).find(a=>a.tool==='web_search'&&a.status==='pending');assert.ok(searchApproval,'public web search must require an actual approval');const searchResolution=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/approvals/'+searchApproval.id);await page.getByRole('button',{name:'仅本次允许'}).click();const searchResponse=await searchResolution;assert.equal(searchResponse.status(),200);const searchResolved=await searchResponse.json();const searchResult=JSON.parse(String(searchResolved.result));assert.ok(['duckduckgo','bing'].includes(searchResult.source),'search must use a real public search provider');assert.equal(searchResult.query,'example.com Example Domain');assert.ok(searchResult.results.length>0,'public search must return live results');assert.ok(searchResult.results.every(entry=>/^https:\/\//.test(entry.url)));const searchAudit=await page.evaluate(async()=>fetch('/api/system/audit?limit=100').then(r=>r.json()));const searchEvent=(searchAudit.events??[]).find(e=>e.type==='approval.resolved'&&e.tool==='web_search'&&e.result==='allow_once');assert.ok(searchEvent,'approved public search must be audited');await snapshot('P9真实公网抓取与搜索审批结果及审计');return {fetch:{tool:id,url:'https://www.iana.org/help/example-domains',approvalId:approval.id,status:JSON.parse(resolved.result).status,domain:JSON.parse(resolved.result).domain,audit:{type:fetchEvent.type,tool:fetchEvent.tool,result:fetchEvent.result}},search:{tool:'web_search',approvalId:searchApproval.id,source:searchResult.source,count:searchResult.results.length,firstResult:searchResult.results[0],audit:{type:searchEvent.type,tool:searchEvent.tool,result:searchEvent.result}}}
  }})
  await check({id:'AC-TOOL-006-02',scope:'full',title:'禁止审批策略下真实网络工具调用被服务端拒绝且可恢复',run:async()=>{
    await open();const settings=page.getByRole('button',{name:'设置与系统',exact:true});await settings.click();await page.getByRole('button',{name:'模型与权限',exact:true}).click();await page.getByLabel('操作审批').selectOption('never');await page.getByRole('status').filter({hasText:'权限策略已保存'}).waitFor();const permissions=await page.evaluate(async()=>fetch('/api/permissions?sessionId=main').then(r=>r.json()));assert.equal(permissions.approval,'never');await nav.click();await page.getByRole('heading',{name:'能力清单'}).waitFor();const id='web_fetch';const item=await findCapability(id);await item.getByRole('button',{name:'运行'}).click();await page.getByRole('dialog').getByLabel('参数（JSON 对象）').fill('{"url":"https://www.iana.org/help/example-domains","max_bytes":256,"format":"text"}');const denied=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/capabilities/'+id+'/run');await page.getByRole('dialog').getByRole('button',{name:'提交执行'}).click();const response=await denied;assert.equal(response.status(),403);await page.locator('.system-alert[role="alert"]').waitFor();const approvals=await page.evaluate(async()=>fetch('/api/approvals?sessionId=main').then(r=>r.json()));assert.equal((approvals.approvals??[]).filter(a=>a.tool===id&&a.status==='pending').length,0);await snapshot('P9 网络工具按禁止审批策略 fail-closed');await page.getByRole('dialog').getByRole('button',{name:'取消'}).click();await settings.click();await page.getByRole('button',{name:'模型与权限',exact:true}).click();await page.getByLabel('操作审批').selectOption('ask');await page.getByRole('status').filter({hasText:'权限策略已保存'}).waitFor();return {id,status:response.status(),policyDenied:true,pendingApprovals:0,policyRestored:'ask'}
  }})
  await check({id:'AC-TOOL-007-01',scope:'full',title:'从真实目录读取 L0 分类、L2 能力与 L3 Skill/Schema 详情',run:async()=>{
    await open();const data=await page.evaluate(async()=>fetch('/api/capabilities').then(r=>r.json()));let categories=data.categories??[];assert.ok(categories.some(x=>x.level==='L0'),'catalog must contain a real root category');let capabilities=data.capabilities??[];let cursor=data.nextCursor;for(let i=0;i<20&&cursor;i++){const next=await page.evaluate(async cursor=>fetch('/api/capabilities?cursor='+encodeURIComponent(cursor)).then(r=>r.json()),cursor);capabilities.push(...(next.capabilities??[]));categories=categories.concat(next.categories??[]);cursor=next.nextCursor}assert.ok(categories.some(x=>x.level==='L1'),'catalog must contain actual L1 category nodes');assert.ok(capabilities.some(x=>x.level==='L2'),'registry must expose L2 capability entries');const schema=await page.evaluate(async()=>fetch('/api/capabilities/web_fetch').then(r=>r.json()));assert.equal(schema.capability.level,'L3');assert.equal(schema.capability.schema.required[0],'url');const skill=await page.evaluate(async()=>fetch('/api/capabilities/skill.acceptance-note').then(r=>r.json()));assert.equal(skill.capability.level,'L3');assert.match(skill.capability.content,/harmless local documentation sample/);await snapshot('P9目录 L0 到 L3 真实能力详情');return {categories:categories.map(x=>x.level),capabilities:capabilities.length,schema:{id:schema.capability.id,level:schema.capability.level,required:schema.capability.schema.required},skill:{id:skill.capability.id,level:skill.capability.level,version:skill.capability.version}}
  }})
  await check({id:'AC-TOOL-007-02',scope:'full',title:'目录内未安装 Skill/MCP 节点无启用和运行假入口',run:async()=>{
    await open();const skill=await findCapability('skill.unavailable-note');const toggle=skill.locator('.toggle');assert.equal(await toggle.isDisabled(),true);assert.equal(await skill.getByRole('button',{name:'运行'}).count(),0);const mcp=page.locator('.system-card-wide').filter({has:page.getByRole('heading',{name:/MCP 接入/})}).locator('.capability-row').filter({hasText:'Unavailable acceptance MCP'});assert.equal(await mcp.getByRole('button',{name:'Unavailable acceptance MCP启用'}).isDisabled(),true);const registered=await page.evaluate(async()=>fetch('/api/capabilities/mcp').then(r=>r.json()));assert.equal(registered.servers.find(s=>s.id==='acceptance-unavailable').available,false);await snapshot('P9未安装节点无虚假能力入口');return {skillEnabled:false,skillRunnable:false,mcpEnabled:false,mcpAvailable:false}
  }})

  await check({id:'TC-P9-E3',scope:'full',title:'375px 下键盘完成目录搜索、Skill 详情与本机 MCP echo 审批执行，焦点可见且页面无横溢',run:async()=>{
    await page.setViewportSize({width:375,height:812})
    const measure=async()=>page.evaluate(()=>({width:innerWidth,documentWidth:document.documentElement.scrollWidth,bodyWidth:document.body.scrollWidth}))
    const assertNoOverflow=async label=>{
      const geometry=await measure()
      assert(geometry.documentWidth<=geometry.width+1&&geometry.bodyWidth<=geometry.width+1,`${label} overflows 375px: ${JSON.stringify(geometry)}`)
      return geometry
    }
    const initialGeometry=await assertNoOverflow('tools catalog')
    const tabTo=async target=>{
      for(let index=0;index<140;index++) {
        if(await target.evaluate(element=>element===document.activeElement)) {
          assert.equal(await target.evaluate(element=>element.matches(':focus-visible')),true,'keyboard focus must be visibly indicated')
          return
        }
        await page.keyboard.press('Tab')
      }
      throw new Error('Tab navigation did not reach '+(await target.getAttribute('aria-label')||await target.innerText()))
    }
    await tabTo(nav)
    await page.keyboard.press('Enter')
    await page.getByRole('heading',{name:'能力清单'}).waitFor()
    await page.waitForFunction(()=>{const grid=document.querySelector('.capability-grid');return !!grid&&!grid.innerText.includes('正在读取本机能力清单…')})
    const query=page.getByLabel('搜索能力')
    const searchByKeyboard=async id=>{
      await tabTo(query)
      await page.keyboard.press('ControlOrMeta+A')
      await page.keyboard.insertText(id)
      await page.keyboard.press('Enter')
      await page.waitForFunction(()=>!document.querySelector('.capability-grid')?.innerText.includes('正在读取本机能力清单…'))
      const row=cards.filter({has:page.locator('.capability-id').filter({hasText:id})})
      await row.waitFor()
      return row
    }

    const skill=await searchByKeyboard('skill.acceptance-note')
    const skillToggle=skill.locator('button.toggle')
    const skillWasEnabled=await skillToggle.getAttribute('aria-pressed')==='true'
    const setSkillEnabledByKeyboard=async enabled=>{
      if((await skillToggle.getAttribute('aria-pressed')==='true')===enabled)return
      await tabTo(skillToggle)
      const changed=page.waitForResponse(response=>response.request().method()==='PUT'&&new URL(response.url()).pathname==='/api/capabilities/skill.acceptance-note')
      await page.keyboard.press('Enter')
      assert.equal((await changed).status(),200,'keyboard toggle must persist the real Skill state')
      await page.waitForFunction(async expected=>{
        const response=await fetch('/api/capabilities/skill.acceptance-note',{cache:'no-store'})
        if(!response.ok)return false
        const body=await response.json()
        return body.capability?.enabled===expected
      },enabled)
    }
    await setSkillEnabledByKeyboard(true)
    const skillRead=await page.evaluate(async()=>fetch('/api/capabilities/skill.acceptance-note',{cache:'no-store'}).then(response=>response.json()))
    assert.equal(skillRead.capability.enabled,true)
    assert.match(skillRead.capability.content,/harmless local documentation sample/)
    const details=skill.getByRole('button',{name:'详情',exact:true})
    await tabTo(details)
    const detailResponse=page.waitForResponse(response=>response.request().method()==='GET'&&new URL(response.url()).pathname==='/api/capabilities/skill.acceptance-note')
    await page.keyboard.press('Enter')
    assert.equal((await detailResponse).status(),200)
    const detail=page.getByRole('dialog')
    await detail.getByRole('heading',{name:'Acceptance note'}).waitFor()
    assert.match(await detail.locator('pre').innerText(),/harmless local documentation sample/)
    const detailClose=detail.getByRole('button',{name:'关闭',exact:true})
    await tabTo(detailClose)
    await page.keyboard.press('Enter')
    await detail.waitFor({state:'hidden'})
    if(!skillWasEnabled)await setSkillEnabledByKeyboard(false)
    await snapshot('P9 375px键盘搜索并读取Skill详情')

    const executable=await searchByKeyboard('mcp.acceptance-echo.echo')
    const runButton=executable.getByRole('button',{name:'运行',exact:true})
    await tabTo(runButton)
    await page.keyboard.press('Enter')
    const runDialog=page.getByRole('dialog')
    await runDialog.getByLabel('参数（JSON 对象）').waitFor()
    const args=runDialog.getByLabel('参数（JSON 对象）')
    await tabTo(args)
    await page.keyboard.press('ControlOrMeta+A')
    await page.keyboard.insertText('{"message":"keyboard-e3"}')
    const argsBounds=await args.evaluate(element=>{const rect=element.getBoundingClientRect();return {left:rect.left,right:rect.right,width:innerWidth}})
    assert(argsBounds.left>=0&&argsBounds.right<=argsBounds.width+1,`run arguments are clipped at 375px: ${JSON.stringify(argsBounds)}`)
    const submit=runDialog.getByRole('button',{name:'提交执行',exact:true})
    await tabTo(submit)
    const runResponse=page.waitForResponse(response=>response.request().method()==='POST'&&new URL(response.url()).pathname==='/api/capabilities/mcp.acceptance-echo.echo/run')
    await page.keyboard.press('Enter')
    const response=await runResponse
    assert.equal(response.status(),202,'the real MCP echo must enter the normal user approval flow')
    const pending=await response.json()
    const approvalId=pending.approvalId
    assert(approvalId)
    const approval=page.locator('.approval-card').filter({hasText:'mcp.acceptance-echo.echo'})
    await approval.waitFor()
    const allow=approval.getByRole('button',{name:'仅本次允许',exact:true})
    await tabTo(allow)
    const approvalResponse=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/approvals/'+approvalId)
    await page.keyboard.press('Enter')
    const accepted=await approvalResponse
    assert.equal(accepted.status(),200)
    const receipt=await accepted.json()
    assert.equal(receipt.status,'approved')
    const receiptContent=typeof receipt.result==='string'?JSON.parse(receipt.result):receipt.result
    assert.deepEqual(receiptContent,{content:[{type:'text',text:'echo:keyboard-e3'}]},'approved local MCP receipt must contain the exact fixture echo result')
    const resultCard=page.locator('.result-card')
    const visibleResult=JSON.parse(await resultCard.locator('pre').innerText())
    assert.deepEqual(visibleResult,receiptContent,'visible result must match the durable approval receipt')
    assert.equal(visibleResult.content.filter(item=>item.type==='text').length,1)
    assert.equal(visibleResult.content[0].text,'echo:keyboard-e3')
    await assertNoOverflow('tools result')
    await snapshot('P9 375px键盘审批本机MCP回显并读取结果')
    const closeResult=resultCard.getByRole('button',{name:'关闭',exact:true})
    await tabTo(closeResult)
    await page.keyboard.press('Enter')
    await resultCard.waitFor({state:'hidden'})
    const refresh=page.getByRole('button',{name:'刷新',exact:true})
    await tabTo(refresh)
    assert.equal(await refresh.isVisible(),true,'after closing the result, keyboard focus can return to tools controls')
    await assertNoOverflow('tools page restored')
    await snapshot('P9 工具结果关闭后焦点返回页面操作')
    return {viewport:375,initialGeometry,finalGeometry:await measure(),keyboardSearch:true,skillDetail:true,capability:'mcp.acceptance-echo.echo',result:visibleResult,approvalId,keyboardApproval:true,focusVisible:true,noHorizontalOverflow:true}
  }})
}
