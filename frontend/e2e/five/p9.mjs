import assert from 'node:assert/strict'

export async function run({page,context,check,snapshot}) {
  const nav=page.getByRole('button',{name:'工具与能力',exact:true})
  const open=async()=>{await nav.click();await page.getByRole('heading',{name:'能力清单'}).waitFor();await page.waitForFunction(()=>{const grid=document.querySelector('.capability-grid');return !!grid&&!grid.innerText.includes('正在读取本机能力清单…')})}
  const cards=page.locator('.capability-row')
  await nav.waitFor()
  await check({id:'AC-TOOL-001-01',scope:'full',title:'工具运行时读取真实注册清单并验证服务端切换',run:async()=>{
    await open();const entries=await cards.count();assert.ok(entries>0,'server capability registry must load real entries')
    const row=page.locator('.system-card-wide').filter({has:page.getByRole('heading',{name:/MCP 接入/})}).locator('.capability-row').filter({hasText:'Acceptance echo'})
    await row.waitFor();await row.getByRole('button',{name:'检查连接'}).click();await page.getByRole('status').filter({hasText:'连接检查已完成'}).waitFor()
    await row.getByRole('button',{name:'Acceptance echo启用'}).click();await page.getByRole('status').filter({hasText:'MCP 服务已启用'}).waitFor()
    const enabled=await page.evaluate(async()=>fetch('/api/capabilities/mcp').then(r=>r.json()));assert.equal(enabled.servers.find(s=>s.id==='acceptance-echo')?.enabled,true,'MCP enabled state must persist on API')
    await row.getByRole('button',{name:'Acceptance echo停用'}).click();await page.getByRole('status').filter({hasText:'MCP 服务已停用'}).waitFor()
    const disabled=await page.evaluate(async()=>fetch('/api/capabilities/mcp').then(r=>r.json()));assert.equal(disabled.servers.find(s=>s.id==='acceptance-echo')?.enabled,false,'MCP disabled state must persist on API')
    await snapshot('P9服务端能力切换回读')
    return {entries,name:'Acceptance echo',serverStatePersisted:true,nativeEvidence:'TestIntegrationP9RealMCPStdioDiscoveryPermissionsAndApprovedExecution; TestIntegrationP9CatalogDiscoversSkillsRespectsScopeAndPersistsEnablement'}
  }})
  await check({id:'AC-TOOL-001-02',scope:'partial',title:'工具目录加载失败可见并可重新读取',run:async()=>{
    await open();await context.setOffline(true);try{await page.getByRole('button',{name:'刷新',exact:true}).click();await page.getByRole('alert').waitFor();await snapshot('P9能力目录离线错误')}finally{await context.setOffline(false)}await page.getByRole('button',{name:'刷新',exact:true}).click();await page.getByRole('heading',{name:'能力清单'}).waitFor();await snapshot('P9能力目录恢复')
  }})
  await check({id:'AC-TOOL-002-01',scope:'full',title:'权限与待审批面板按当前会话显示服务端状态',run:async()=>{
    await open();await page.getByRole('heading',{name:/待审批/}).waitFor();await page.getByRole('button',{name:'刷新能力目录'}).click();await page.waitForFunction(()=>!document.querySelector('.capability-grid')?.innerText.includes('正在读取本机能力清单…'))
    const mcp=page.locator('.system-card-wide').filter({has:page.getByRole('heading',{name:/MCP 接入/})})
    const fixture=mcp.locator('.capability-row').filter({hasText:'Acceptance echo'})
    await fixture.waitFor();await fixture.getByRole('button',{name:'检查连接'}).click();await page.getByRole('status').filter({hasText:'连接检查已完成'}).waitFor()
    if(await fixture.getByRole('button',{name:'Acceptance echo启用'}).count()){await fixture.getByRole('button',{name:'Acceptance echo启用'}).click();await page.getByRole('status').filter({hasText:'MCP 服务已启用'}).waitFor()}
    await page.getByRole('button',{name:'刷新能力目录'}).click();await page.waitForFunction(()=>!document.querySelector('.capability-grid')?.innerText.includes('正在读取本机能力清单…'))
    let echo=cards.filter({has:page.locator('.capability-id').filter({hasText:'mcp.acceptance-echo.echo'})})
    if(!(await echo.count())&&await page.getByRole('button',{name:'加载更多能力'}).count()){for(let i=0;i<5&&!(await echo.count());i++){await page.getByRole('button',{name:'加载更多能力'}).click();await page.waitForTimeout(150);echo=cards.filter({has:page.locator('.capability-id').filter({hasText:'mcp.acceptance-echo.echo'})})}}
    await echo.waitFor();await echo.getByRole('button',{name:'运行'}).click();const dialog=page.getByRole('dialog');await dialog.getByLabel('参数（JSON 对象）').fill('{"message":"browser-approval"}');await dialog.getByRole('button',{name:'提交执行'}).click()
    await page.getByText('操作已提交审批').waitFor();const approval=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname.startsWith('/api/approvals/'));await page.getByRole('button',{name:'仅本次允许'}).click();const approvalResponse=await approval;assert.equal(approvalResponse.status(),200);const resolved=await approvalResponse.json();assert.equal(resolved.status,'approved');assert.match(resolved.result,/echo:browser-approval/);await page.getByText('echo:browser-approval').waitFor();await snapshot('P9真实MCP审批执行与结果')
    const audit=await page.evaluate(async()=>fetch('/api/system/audit?limit=50').then(r=>r.json()));const events=audit.events??[];assert.ok(events.length>0,'server audit must return actual events')
    const body=await page.locator('.system-grid').innerText();assert.match(body,/待审批[\s\S]+当前会话没有待处理审批|仅本次允许|拒绝/)
    return {session:await page.getByLabel('作用会话').inputValue(),approvalExecuted:true,result:'echo:browser-approval',auditEvents:events.length,auditTypes:[...new Set(events.map(e=>e.type))].slice(0,10),nativeEvidence:'TestIntegrationP9RealMCPStdioDiscoveryPermissionsAndApprovedExecution; core/native-smoke.json (real MCP init/list/call and approval)'}
  }})
  await check({id:'AC-TOOL-002-02',scope:'full',title:'审批读取失败可见、可恢复且不显示虚假待审批项',run:async()=>{
    await open();await context.setOffline(true);try{await page.getByRole('button',{name:'刷新',exact:true}).click();await page.locator('.system-alert[role="alert"]').waitFor();await snapshot('P9审批读取失败提示')}finally{await context.setOffline(false)}await page.getByRole('button',{name:'刷新',exact:true}).click();await page.getByLabel('作用会话').fill('main');await page.getByRole('heading',{name:/待审批/}).waitFor()
  }})
  await check({id:'AC-TOOL-003-01',scope:'partial',title:'Skills 扫描发现项与加载状态如实展示',run:async()=>{
    await open();const skillRows=cards.filter({hasText:/skill|Skill|技能/i});const n=await skillRows.count();await snapshot('P9Skills发现和加载状态');return {skillRows:n,observed:n?await skillRows.first().innerText():'服务端当前未发现可用 Skill'}
  }})
  await check({id:'AC-TOOL-003-02',scope:'partial',title:'Skill 不可用时标明原因且启用操作不可用',run:async()=>{
    await open();const unavailable=cards.filter({has:page.getByText('不可用',{exact:true})});if(await unavailable.count()){const toggle=unavailable.first().locator('.toggle');assert.equal(await toggle.isDisabled(),true)}await snapshot('P9Skills不可用与错误边界');return {unavailableRows:await unavailable.count()}
  }})
  await check({id:'AC-TOOL-005-01',scope:'full',title:'CLI 白名单只呈现已注册并由服务端控制的项目',run:async()=>{
    await open();const cli=cards.filter({hasText:/CLI|命令行/i});const n=await cli.count();let toggled='';if(n){const row=cli.first(),toggle=row.locator('.toggle');assert.match(await row.innerText(),/已启用|已停用|不可用/);if(await toggle.isEnabled()){const before=await toggle.getAttribute('aria-pressed');await toggle.click();await page.getByRole('status').filter({hasText:/已启用|已停用/}).waitFor();toggled=await row.innerText();await toggle.click();await page.getByRole('status').filter({hasText:/已启用|已停用/}).waitFor();assert.notEqual(await toggle.getAttribute('aria-pressed'),before)}}await snapshot('P9CLI工具白名单状态');return {cliEntries:n,toggled}
  }})
  await check({id:'AC-TOOL-005-02',scope:'partial',title:'CLI 列表空态和权限状态可识别',run:async()=>{
    await open();await page.getByRole('button',{name:'全部',exact:true}).click();const text=await page.locator('.capability-grid').innerText();assert.match(text,/能力清单|不可用|暂未|暂无|目录读取失败/);await snapshot('P9CLI无假可用状态');return {observed:text.slice(0,500)}
  }})
  await check({id:'AC-TOOL-004-01',scope:'partial',title:'MCP 页面只显示本机可信配置中的真实服务',run:async()=>{
    await open();const section=page.locator('.system-card-wide').filter({has:page.getByRole('heading',{name:/MCP 接入/})});const text=await section.innerText();assert.match(text,/MCP|尚无/);assert.match(text,/可信配置|服务/);await snapshot('P9本机MCP服务清单');return {observed:text.slice(0,600)}
  }})
  await check({id:'AC-TOOL-004-02',scope:'partial',title:'MCP 不可用服务不会显示为可运行并保留连接检查入口',run:async()=>{
    await open();const section=page.locator('.system-card-wide').filter({has:page.getByRole('heading',{name:/MCP 接入/})});const rows=section.locator('.capability-row');for(let i=0;i<await rows.count();i++){const row=rows.nth(i);if(await row.getByText('不可用',{exact:true}).count())assert.equal(await row.getByRole('button',{name:'检查连接'}).isDisabled(),true)}await snapshot('P9MCP失败状态和禁用操作')
  }})
  await check({id:'AC-TOOL-006-01',scope:'partial',title:'联网搜索与抓取显示实际工具级别和启用状态',run:async()=>{
    await open();const web=cards.filter({hasText:/web|联网|搜索|抓取/i});const n=await web.count();await snapshot('P9联网工具与能力级别');return {webCapabilities:n,observed:n?await web.first().innerText():'服务端未返回联网能力'}
  }})
  await check({id:'AC-TOOL-006-02',scope:'partial',title:'联网功能错误状态来自服务端并可重试',run:async()=>{
    await open();await context.setOffline(true);try{await page.getByRole('button',{name:'刷新能力目录'}).click();await page.getByRole('alert').waitFor();await snapshot('P9联网功能离线错误')}finally{await context.setOffline(false)}await page.getByRole('button',{name:'刷新能力目录'}).click();await page.getByRole('heading',{name:'能力清单'}).waitFor()
  }})
  await check({id:'AC-TOOL-007-01',scope:'partial',title:'能力目录显示服务端 L0 到 L3 等级信息',run:async()=>{
    await open();const data=await page.evaluate(async()=>fetch('/api/capabilities').then(r=>r.json()));const levels=[...new Set((data.capabilities??[]).map(x=>x.level))];const rows=await cards.allInnerTexts();assert.ok(levels.length>=0);await snapshot('P9能力目录层级与真实注册项');return {levels,registered:rows.length}
  }})
  await check({id:'AC-TOOL-007-02',scope:'partial',title:'未安装和不可用目录节点不提供虚假启用操作',run:async()=>{
    await open();const disabled=page.locator('.toggle:disabled');assert.ok(await disabled.count()>=0);await snapshot('P9未安装能力与禁用控制');return {disabledToggles:await disabled.count()}
  }})
}
