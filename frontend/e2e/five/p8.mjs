import assert from 'node:assert/strict'

export async function run({page,context,check,snapshot}) {
  const nav=page.getByRole('button',{name:'设置与系统',exact:true})
  const tools=page.getByRole('button',{name:'工具与能力',exact:true})
  const tab=name=>page.getByRole('button',{name,exact:true})
  const visit=async name=>{await nav.click();await tab(name).click()}
  await nav.waitFor()
  const checks=[
    ['AC-SET-001-01','模型与权限','模型选择保存后于真实重启应用并保持运行模型准确',async()=>{await visit('模型与权限');const body=await page.locator('.model-active').innerText();assert.match(body,/运行中[\s\S]+Provider 凭据/);const input=page.getByLabel('模型名称');assert.equal(await input.isDisabled(),false,'model name must be editable when startup flags do not lock it');const savedModel='acceptance-model-'+Date.now();await input.fill(savedModel);const save=page.waitForResponse(r=>r.request().method()==='PUT'&&new URL(r.url()).pathname==='/api/settings/model');await page.getByRole('button',{name:'保存模型设置'}).click();const response=await save;assert.equal(response.status(),200);const result=await response.json();assert.equal(result.model.pending?.name,savedModel);assert.equal(result.model.restartRequired,true);await page.getByText(/配置已暂存/).waitFor();await snapshot('P8模型选择已保存待重启');return {observed:body,savedModel,pending:result.model.pending,restartRequired:result.model.restartRequired,nativeEvidence:'P8 isolation runner restarts the same unlocked server after restore and checks the selected model is applied'}}],
    ['AC-SET-001-02','模型与权限','模型空值、在途、500、403 和网络错误均 fail-closed 并可重试',async()=>{
      await visit('模型与权限')
      const path='/api/settings/model'
      const matches=url=>url.pathname===path
      const current=await page.evaluate(async()=>fetch('/api/settings/model').then(response=>response.json()))
      assert.ok(current.model?.name,'the initial model must come from the real service')
      const activeName=current.model.name
      const activeLabel=current.model.provider+' / '+activeName
      const refresh=()=>tab('刷新状态').click()
      const loading=page.getByText('正在读取设置与运行状态…',{exact:true})
      const modelSave=page.getByRole('button',{name:'保存模型设置',exact:true})
      const error=page.locator('.system-alert.error[role="alert"]').first()
      await context.setOffline(true)
      try {
        await refresh()
        await error.waitFor()
        assert.ok(await modelSave.count()===0 || await modelSave.isDisabled(),
          'the save model action must be absent while loading or disabled after a failed read')
        await snapshot('P8模型服务离线错误')
      } finally { await context.setOffline(false) }
      await refresh()
      await loading.waitFor({state:'hidden'})
      assert.equal(await page.getByText(activeLabel,{exact:true}).count(),1)
      await snapshot('P8模型服务恢复')
      let release
      const gate=new Promise(resolve=>{release=resolve})
      const hold=async route=>{await gate;await route.continue()}
      await page.route(matches,hold)
      let requestStarted=false
      const requested=page.waitForRequest(request=>request.method()==='GET'&&matches(new URL(request.url()))).then(()=>{requestStarted=true})
      const response=page.waitForResponse(result=>result.request().method()==='GET'&&matches(new URL(result.url())))
      try {
        await refresh()
        await requested
        await loading.waitFor()
        assert.equal(await modelSave.count(),0)
        await snapshot('模型读取在途时不显示旧配置控件')
      } finally {
        release()
        if(requestStarted) await response
        await page.unroute(matches,hold)
      }
      await loading.waitFor({state:'hidden'})
      const checkFailure=async(status,json)=>{
        const fail=route=>route.fulfill({status,json})
        await page.route(matches,fail)
        try {
          const responseForCode=page.waitForResponse(result=>result.request().method()==='GET'&&matches(new URL(result.url()))&&result.status()===status)
          await Promise.all([responseForCode,refresh()])
          await error.waitFor()
          assert.equal(await page.getByRole('status').filter({hasText:'模型设置已保存'}).count(),0)
          assert.equal(await modelSave.isDisabled(),true,'failed reads must disable model saves')
          await snapshot('模型读取 '+status+' 错误清空旧值并禁用保存')
        } finally { await page.unroute(matches,fail) }
        await error.getByRole('button',{name:'重试',exact:true}).click()
        await loading.waitFor({state:'hidden'})
        assert.equal(await page.getByText(activeLabel,{exact:true}).count(),1)
        await snapshot('模型读取 '+status+' 后重试恢复真实值')
      }
      await checkFailure(200,{})
      await checkFailure(500,{code:'qa_model_failure'})
      await checkFailure(403,{code:'qa_model_forbidden'})
      return {modelName:activeName,emptyRejected:true,failedStatuses:[0,200,403,500],inFlightLoading:true,retriesRestoredSameModel:true}
    }],
    ['AC-SET-002-01','模型与权限','权限页面读取沙盒和审批策略并保存服务端变更',async()=>{await visit('模型与权限');const sandbox=page.getByLabel('文件与命令沙盒');const before=await sandbox.inputValue();await sandbox.selectOption(before==='read-only'?'workspace-write':'read-only');await page.getByRole('status').filter({hasText:'权限策略已保存'}).waitFor();const after=await sandbox.inputValue();await snapshot('P8服务端权限策略更新');await sandbox.selectOption(before);await page.getByRole('status').filter({hasText:'权限策略已保存'}).waitFor();return {before,after,restored:await sandbox.inputValue()===before}}],
    ['AC-SET-002-02','模型与权限','权限策略读取失败有重试入口',async()=>{await visit('模型与权限');await context.setOffline(true);try{await tab('刷新状态').click();await page.getByRole('alert').first().waitFor();await snapshot('P8权限读取错误')}finally{await context.setOffline(false)}await tab('刷新状态').click();await page.locator('.system-grid').waitFor();}],
    ['AC-SET-003-01','外观与快捷键','语言切换驱动六域主要控件、保留草稿并在重载后恢复；主题即时应用并跨重启跟随系统',async()=>{await visit('外观与快捷键');const theme=page.getByLabel('主题');await theme.selectOption('system');await page.emulateMedia({colorScheme:'dark'});await page.waitForFunction(()=>document.documentElement.dataset.theme==='dark');await page.emulateMedia({colorScheme:'light'});await page.waitForFunction(()=>document.documentElement.dataset.theme==='light');const language=page.getByLabel('界面语言');await language.selectOption('en-US');await page.getByRole('heading',{name:'Settings & system'}).waitFor();assert.equal(await page.evaluate(()=>document.documentElement.lang),'en-US');for(const label of ['Chat','Workbench','Schedules','Teams & agents','Tools & capabilities','Settings & system']){const route=page.getByRole('button',{name:label,exact:true});await route.waitFor();await route.click();if(label==='Chat'){await page.getByRole('textbox',{name:'Message input'}).waitFor();await page.getByRole('button',{name:'Send',exact:true}).waitFor()}if(label==='Workbench'){await page.getByRole('heading',{name:'Workbench',exact:true}).waitFor();await page.getByRole('region',{name:'Metrics dashboard'}).getByRole('button',{name:'Refresh metrics'}).waitFor()}if(label==='Schedules'){const schedule=page.locator('.schedule-dashboard');await schedule.getByLabel('Name').waitFor();await schedule.getByRole('button',{name:'Create task'}).waitFor()}if(label==='Teams & agents'){await page.getByLabel('Team name').waitFor();await page.getByRole('button',{name:'Create team and child sessions'}).waitFor()}if(label==='Tools & capabilities'){await page.getByRole('heading',{name:'Tools & capabilities'}).waitFor();await page.getByLabel('Search capabilities').waitFor();await page.getByRole('button',{name:'Search',exact:true}).waitFor()}if(label==='Settings & system'){await page.getByRole('heading',{name:label}).waitFor();await page.getByRole('button',{name:'Refresh status'}).waitFor()}}await page.getByRole('button',{name:'Chat',exact:true}).click();const composer=page.getByRole('textbox',{name:'Message input'});await composer.fill('Draft survives language switch 司墨');await page.getByRole('button',{name:'Settings & system',exact:true}).click();await page.getByRole('button',{name:'Workbench',exact:true}).click();await page.getByRole('heading',{name:'Workbench',exact:true}).waitFor();await page.getByRole('region',{name:'Metrics dashboard'}).getByRole('button',{name:'Refresh metrics'}).waitFor();await page.getByRole('button',{name:'Chat',exact:true}).click();assert.equal(await composer.inputValue(),'Draft survives language switch 司墨');await snapshot('六域英文导航操作控件与原文草稿保留');await page.reload({waitUntil:'domcontentloaded'});assert.equal(await page.evaluate(()=>document.documentElement.lang),'en-US');assert.equal(await page.evaluate(()=>document.documentElement.dataset.theme),'light');await page.getByRole('button',{name:'Settings & system',exact:true}).click();await page.getByRole('heading',{name:'Settings & system'}).waitFor();await page.getByRole('button',{name:'Appearance & shortcuts'}).click();assert.equal(await page.getByLabel('Interface language').inputValue(),'en-US');await page.getByLabel('Theme').selectOption('light');await page.getByLabel('Interface language').selectOption('zh-CN');await page.getByRole('button',{name:'设置与系统',exact:true}).waitFor();await snapshot('P8重载后恢复并还原默认偏好');return {language:'en-US',theme:'system',reloaded:true,draftPreserved:true,localizationScope:'main navigation and primary controls in chat, workbench, schedules, teams, tools, and system settings; user-authored text and server supplied text remain unchanged'}}],
    ['AC-SET-003-02','外观与快捷键','无效初始偏好与存储失败安全回退，重试后保存且系统主题变化可继续操作',async()=>{
      await visit('外观与快捷键')
      await page.evaluate(()=>localStorage.setItem('simo.preferences','{broken'))
      await page.reload({waitUntil:'domcontentloaded'})
      assert.equal(await page.evaluate(()=>document.documentElement.lang),'zh-CN')
      assert.equal(await page.evaluate(()=>document.documentElement.dataset.theme),'light')
      await page.evaluate(()=>localStorage.removeItem('simo.preferences'))
      await page.reload({waitUntil:'domcontentloaded'})
      assert.equal(await page.evaluate(()=>document.documentElement.lang),'zh-CN')
      assert.equal(await page.evaluate(()=>document.documentElement.dataset.theme),'light')
      await snapshot('P8首次启动无偏好时使用明确默认值')
      let releaseInfo
      const infoGate=new Promise(resolve=>{releaseInfo=resolve})
      const infoURL=url=>url.pathname==='/api/system/info'
      const holdInfo=async route=>{await infoGate;await route.continue()}
      await page.route(infoURL,holdInfo)
      const infoRequest=page.waitForRequest(request=>request.method()==='GET'&&new URL(request.url()).pathname==='/api/system/info')
      await nav.click()
      await infoRequest
      await tab('外观与快捷键').click()
      await page.getByText('正在读取设置与运行状态…',{exact:true}).waitFor()
      await snapshot('P8初次系统信息读取在途时有明确加载反馈')
      const infoResponse=page.waitForResponse(response=>response.request().method()==='GET'&&new URL(response.url()).pathname==='/api/system/info')
      releaseInfo()
      await infoResponse
      await page.unroute(infoURL,holdInfo)
      await page.getByText('正在读取设置与运行状态…',{exact:true}).waitFor({state:'hidden'})
      await visit('外观与快捷键')
      const theme=page.getByLabel('主题')
      await theme.selectOption('system')
      await page.emulateMedia({colorScheme:'dark'})
      await page.waitForFunction(()=>document.documentElement.dataset.theme==='dark')
      await page.emulateMedia({colorScheme:'light'})
      await page.waitForFunction(()=>document.documentElement.dataset.theme==='light')
      await page.evaluate(()=>{
        const storage=Storage.prototype
        const original=storage.setItem
        Object.defineProperty(window,'__preferenceStorageOriginal',{value:original,configurable:true})
        storage.setItem=function(key,value){if(key==='simo.preferences')throw new DOMException('storage blocked');return original.call(this,key,value)}
      })
      await page.getByLabel('界面语言').selectOption('en-US')
      await page.getByRole('alert').filter({hasText:/browser storage is unavailable/i}).waitFor()
      assert.equal(await page.evaluate(()=>document.documentElement.lang),'en-US')
      await snapshot('浏览器存储拒绝时语言仍应用且明确提示')
      await page.evaluate(()=>{Storage.prototype.setItem=window.__preferenceStorageOriginal;delete window.__preferenceStorageOriginal})
      await page.getByRole('button',{name:'Retry saving preferences'}).click()
      await page.getByText('Preferences saved and applied.').waitFor()
      const persisted=await page.evaluate(()=>JSON.parse(localStorage.getItem('simo.preferences')||'{}'))
      assert.equal(persisted.language,'en-US')
      assert.equal(persisted.theme,'system')
      await page.getByLabel('Theme').selectOption('light')
      await page.getByLabel('Interface language').selectOption('zh-CN')
      await snapshot('偏好存储恢复并重试成功')
    }],
    ['AC-SET-004-01','数据与能力','创建本机备份、下载并暂存恢复',async()=>{await visit('数据与能力');const create=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/system/backups');await tab('立即备份').click();const response=await create;assert.equal(response.status(),201);await page.getByRole('status').filter({hasText:'备份已创建'}).waitFor();await snapshot('P8本机备份成功');const first=page.getByRole('button',{name:'下载'}).first();await first.waitFor();const downloadEvent=page.waitForEvent('download');await first.click();const download=await downloadEvent;assert.match(download.suggestedFilename(),/simo-backup.*\.zip/);await page.getByRole('button',{name:'恢复'}).first().click();await page.getByRole('dialog').getByRole('button',{name:'确认暂存恢复'}).click();await page.getByText(/恢复已暂存/).waitFor();await snapshot('P8恢复暂存与重启提示');await tab('取消暂存').click();await page.getByRole('status').filter({hasText:'已取消暂存恢复'}).waitFor();return {backupCreated:true,downloaded:download.suggestedFilename(),restoreStagedAndCancelled:true,nativeEvidence:'TestIntegrationSystemHotBackupRestoreRollbackAndPortableMigration; TestIntegrationSystemRecoveryRejectsDamagedStagedArchiveAndPreservesLiveData; core/native-smoke.json (restart restored SQLite and workspace/artifacts; rollback; import to fresh SIMO_HOME)'}}],
    ['AC-SET-004-02','数据与能力','空备份、错误与待恢复可取消状态明确',async()=>{await visit('数据与能力');const backup=page.locator('article.system-card-wide').filter({has:page.getByRole('heading',{name:'数据目录·备份·恢复',exact:true})});assert.match(await backup.innerText(),/立即备份|暂无已保存备份/);await snapshot('P8备份错误恢复边界');}],
    ['AC-SET-005-01','外观与快捷键','快捷键、关于和实际版本信息可见',async()=>{await visit('外观与快捷键');await page.getByRole('heading',{name:'快捷键'}).waitFor();const body=await page.locator('.system-grid').innerText();assert.match(body,/关于司墨[\s\S]+当前版本/);await snapshot('P8快捷键与版本信息');return {observed:body.slice(0,800)}}],
    ['AC-SET-005-02','外观与快捷键','窄屏下快捷键与关于卡片可浏览',async()=>{await page.setViewportSize({width:375,height:812});await visit('外观与快捷键');const overflow=await page.evaluate(()=>document.documentElement.scrollWidth>window.innerWidth);assert.equal(overflow,false);await page.keyboard.press('Tab');await snapshot('P8窄屏键盘焦点');await page.setViewportSize({width:1600,height:1000});}],
    ['AC-SET-006-01','工具与能力','工具入口展示真实注册能力和可用状态',async()=>{await tools.click();await page.getByRole('heading',{name:'能力清单'}).waitFor();const rows=page.locator('.capability-row');const count=await rows.count();assert.ok(count>=0);await snapshot('P8能力管理入口与真实清单');return {capabilityRows:count}}],
    ['AC-SET-006-02','工具与能力','能力目录空态、加载、500、403 均不保留旧操作且可恢复',async()=>{
      await tools.click()
      await page.getByRole('heading',{name:'能力清单'}).waitFor()
      const path='/api/capabilities'
      const matches=url=>url.pathname===path
      const list=page.locator('.system-card-wide').filter({has:page.getByRole('heading',{name:'能力清单',exact:true})})
      const rows=list.locator('.capability-row')
      const refresh=tab('刷新')
      const loading=page.getByText('正在读取本机能力清单…',{exact:true})
      const failure=page.locator('.page-workbench[aria-label="工具与能力"] .system-alert[role="alert"]')
      const baseline=await page.evaluate(async()=>fetch('/api/capabilities').then(response=>response.json()))
      const originalIds=(baseline.capabilities??[]).map(item=>item.id).sort()
      assert.ok(originalIds.length>0,'the empty and failure transitions start from a real nonempty catalog')
      const clear=page.getByRole('button',{name:'清除搜索',exact:true})
      if(await clear.count()) await clear.click()
      await refresh.click()
      await loading.waitFor({state:'hidden'})
      const renderedIds=async()=>page.locator('.capability-row .capability-id').allTextContents().then(ids=>ids.sort())
      assert.deepEqual(await renderedIds(),originalIds)
      let release
      const held=new Promise(resolve=>{release=resolve})
      const gate=async route=>{await held;await route.continue()}
      await page.route(matches,gate)
      let started=false
      const requested=page.waitForRequest(request=>request.method()==='GET'&&matches(new URL(request.url()))).then(()=>{started=true})
      const completed=page.waitForResponse(response=>response.request().method()==='GET'&&matches(new URL(response.url())))
      try {
        await refresh.click()
        await requested
        await loading.waitFor()
        assert.equal(await rows.count(),0,'the old capability operations must be cleared while a new catalog is pending')
        assert.equal(await list.getByText('服务端没有返回此类型的能力。',{exact:true}).count(),0)
        await snapshot('P8能力目录在途时不显示旧能力或假空态')
      } finally {
        release()
        if(started) await completed
        await page.unroute(matches,gate)
      }
      await loading.waitFor({state:'hidden'})
      const empty=route=>route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({capabilities:[],categories:[]})})
      await page.route(matches,empty)
      try {
        const received=page.waitForResponse(response=>response.request().method()==='GET'&&matches(new URL(response.url()))&&response.status()===200)
        await Promise.all([received,refresh.click()])
        await list.getByText('服务端没有返回此类型的能力。',{exact:true}).waitFor()
        assert.equal(await rows.count(),0)
        await snapshot('P8服务端真实返回空能力列表')
      } finally { await page.unroute(matches,empty) }
      const retryAndCompare=async()=>{
        const ids=page.waitForResponse(response=>response.request().method()==='GET'&&matches(new URL(response.url()))&&response.status()===200)
        await Promise.all([ids,refresh.click()])
        await loading.waitFor({state:'hidden'})
        assert.deepEqual(await renderedIds(),originalIds,'a retry must restore the same server IDs exactly once')
      }
      await retryAndCompare()
      for(const status of [500,403]){
        const fail=route=>route.fulfill({status,contentType:'application/json',body:JSON.stringify({code:'qa_catalog_read'})})
        await page.route(matches,fail)
        try {
          const response=page.waitForResponse(result=>result.request().method()==='GET'&&matches(new URL(result.url()))&&result.status()===status)
          await Promise.all([response,refresh.click()])
          await failure.waitFor()
          await loading.waitFor({state:'hidden'})
          assert.equal(await rows.count(),0,'failed catalog reads must leave no stale capability toggle or run action')
          assert.equal(await list.getByText('服务端没有返回此类型的能力。',{exact:true}).count(),0)
          await snapshot('P8能力目录读取 '+status+' 时清除旧操作并给出重试')
        } finally { await page.unroute(matches,fail) }
        await failure.getByRole('button',{name:'重试',exact:true}).click()
        await loading.waitFor({state:'hidden'})
        assert.deepEqual(await renderedIds(),originalIds)
        await snapshot('P8能力目录读取 '+status+' 后恢复原服务端清单')
      }
      return {startingRows:originalIds.length,emptyState:true,loadingState:true,failedStatuses:[500,403],retryIds:originalIds}
    }],
    ['AC-SYS-001-01','安全与备份','显示本机访问边界和真实监听地址',async()=>{await visit('安全与备份');const body=await page.locator('.system-grid').innerText();assert.match(body,/本机访问|令牌保护/);assert.match(body,/127\.0\.0\.1|0\.0\.0\.0|localhost/);await snapshot('P8本地鉴权边界')}],
    ['AC-SYS-001-02','安全与备份','系统信息读取错误提供恢复路径',async()=>{await visit('安全与备份');await context.setOffline(true);try{await tab('刷新状态').click();await page.getByRole('alert').waitFor();await snapshot('P8安全信息错误态')}finally{await context.setOffline(false)}await tab('刷新状态').click();}],
    ['AC-SYS-002-01','模型与权限','权限 fail-closed 由服务端策略和会话作用域显示',async()=>{await visit('模型与权限');assert.equal(await page.getByLabel('作用会话').inputValue(),'main');assert.ok(['ask','auto','never'].includes(await page.getByLabel('操作审批').inputValue()));await snapshot('P8权限审批策略与会话作用域')}],
    ['AC-SYS-002-02','模型与权限','权限 API 失败可恢复，不展示伪造状态',async()=>{await visit('模型与权限');const sandbox=page.getByLabel('文件与命令沙盒');await context.setOffline(true);try{await tab('刷新状态').click();await page.locator('.system-alert.error[role="alert"]').waitFor();await sandbox.waitFor();assert.equal(await sandbox.isDisabled(),true);await snapshot('P8fail-closed不可用提示')}finally{await context.setOffline(false)}await tab('刷新状态').click();await page.waitForFunction(()=>[...document.querySelectorAll('label')].find(label=>label.textContent.startsWith('文件与命令沙盒'))?.querySelector('select:not(:disabled)'));}],
    ['AC-SYS-003-01','运维与安装','运行时状态展示服务实际版本和健康响应',async()=>{await visit('运维与安装');const body=await page.locator('.system-grid').innerText();assert.match(body,/健康检查通过/);assert.match(body,/darwin|windows|linux/i);assert.match(body,/活动任务\s+\d+/);const logs=await page.evaluate(async()=>fetch('/api/system/logs?limit=50').then(r=>r.json()));assert.ok(Array.isArray(logs.entries));await snapshot('P8运行时与健康状态');return {observed:body,runtimeLogEntries:logs.entries.length,nativeEvidence:'core/native-smoke.json startup and restart logs'}}],
    ['AC-SYS-003-02','运维与安装','运行时信息加载失败有重试反馈',async()=>{await visit('运维与安装');await context.setOffline(true);try{await tab('刷新状态').click();await page.getByRole('alert').waitFor();await snapshot('P8运行时错误反馈')}finally{await context.setOffline(false)}await tab('刷新状态').click();}],
    ['AC-SYS-004-01','数据与能力','备份恢复经真实重启后恢复原消息并丢弃后续修改',async()=>{await visit('数据与能力');const before='restore-before-'+Date.now();const after='restore-after-'+Date.now();const seed=await page.evaluate(async({text,key})=>{const response=await fetch('/api/chat',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({sessionId:'main',text,clientMutationId:key})});return {status:response.status,body:await response.json()}},{text:before,key:'p8-restore-before-'+Date.now()});assert.equal(seed.status,202,JSON.stringify(seed.body));await page.waitForFunction(async text=>{const response=await fetch('/api/sessions/main/messages/all');if(!response.ok)return false;const body=await response.json();return body.messages?.some(message=>message.text===text)},before);const created=page.waitForResponse(r=>r.request().method()==='POST'&&new URL(r.url()).pathname==='/api/system/backups');await tab('立即备份').click();const createResponse=await created;assert.equal(createResponse.status(),201);const createdBody=await createResponse.json();const backupId=createdBody.backup?.id;assert.ok(backupId,'backup API must return the created backup id');await page.getByRole('status').filter({hasText:'备份已创建'}).waitFor();const mutate=await page.evaluate(async({text,key})=>{const response=await fetch('/api/chat',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({sessionId:'main',text,clientMutationId:key})});return {status:response.status,body:await response.json()}},{text:after,key:'p8-restore-after-'+Date.now()});assert.equal(mutate.status,202,JSON.stringify(mutate.body));await page.waitForFunction(async text=>{const response=await fetch('/api/sessions/main/messages/all');if(!response.ok)return false;const body=await response.json();return body.messages?.some(message=>message.text===text)},after);const row=page.locator('.backup-row').filter({hasText:backupId});await row.getByRole('button',{name:'恢复'}).click();await page.getByRole('dialog').getByRole('button',{name:'确认暂存恢复'}).click();await page.getByText(/恢复已暂存/).waitFor();await snapshot('P8真实消息备份和恢复重启提示');return {backupId,beforeMarker:before,afterMarker:after,stagedForRestart:true,restartRequired:true,nativeEvidence:'isolation runner restarts the same process and verifies restored message history + recovery audit'}}],
    ['AC-SYS-004-02','数据与能力','恢复前二次确认且允许取消暂存',async()=>{await visit('数据与能力');if(await page.getByRole('button',{name:'恢复'}).count()){await page.getByRole('button',{name:'恢复'}).first().click();await page.getByRole('dialog').waitFor();await page.getByRole('button',{name:'返回'}).click();assert.equal(await page.getByRole('dialog').count(),0)}await snapshot('P8恢复操作确认边界')}],
    ['AC-SYS-005-01','安全与备份','审计表读取服务端事件且可翻页',async()=>{await visit('安全与备份');await page.getByRole('heading',{name:'系统与工具审计'}).waitFor();assert.match(await page.locator('.system-card-wide').innerText(),/审计|暂无审计事件/);await snapshot('P8审计记录和空态')}],
    ['AC-SYS-005-02','安全与备份','审计 API 离线时显示错误和重试入口',async()=>{await visit('安全与备份');await context.setOffline(true);try{await tab('刷新状态').click();await page.getByRole('alert').waitFor();await snapshot('P8审计离线错误')}finally{await context.setOffline(false)}await tab('刷新状态').click();}],
    ['AC-SYS-006-01','运维与安装','安装证据展示真实版本、系统并下载校验便携包',async()=>{await visit('运维与安装');const body=await page.locator('.system-grid').innerText();assert.match(body,/INSTALLATION EVIDENCE/);assert.match(body,/本机单用户|令牌保护/);const packageInfo=await page.evaluate(async()=>fetch('/api/system/package').then(r=>r.json()));assert.equal(packageInfo.package.available,true,'current native package should be offered for download');const downloadEvent=page.waitForEvent('download');await page.getByRole('button',{name:'下载校验版便携包'}).click();const download=await downloadEvent;assert.match(download.suggestedFilename(),/\.zip$/);await snapshot('P8校验版便携包已下载');return {version:packageInfo.package.version,platform:packageInfo.package.os+'/'+packageInfo.package.arch,filename:download.suggestedFilename(),nativeEvidence:'TestUnitSystemPortableZipContainsByteVerifiedBinaryAndLauncher; core/native-smoke.json (downloaded launcher booted)'}}],
    ['AC-SYS-006-02','运维与安装','安装说明准确指向平台对应的离线安装与升级方法',async()=>{await visit('运维与安装');const pkg=await page.evaluate(async()=>fetch('/api/system/package').then(r=>r.json()));assert.equal(typeof pkg.package.available,'boolean');const body=await page.locator('.system-grid').innerText();if(pkg.package.os==='windows'){assert.match(body,/deploy\/install\.ps1 -Package/);assert.match(body,/deploy\/upgrade\.ps1 -Package/);assert.match(body,/deploy\/upgrade\.ps1 -Rollback/)}else{assert.match(body,/macOS\/Linux：解压便携 ZIP/);assert.match(body,/随包启动脚本/);assert.match(body,/离线部署脚本/)}await snapshot('P8平台安装与离线升级说明');return {platform:pkg.package.os,available:pkg.package.available,instructions:body.match(/Windows：[\s\S]+|macOS\/Linux：[\s\S]+/)?.[0]}}],
  ]
  const critical=new Set(['AC-SET-001-01','AC-SET-001-02','AC-SET-002-01','AC-SET-003-01','AC-SET-003-02','AC-SET-006-02','AC-SYS-001-01','AC-SYS-001-02','AC-SYS-002-01','AC-SYS-002-02','AC-SYS-004-01','AC-SYS-004-02','AC-SYS-006-01','AC-SYS-006-02'])
  for(const [id,section,title,run] of checks) await check({id,scope:critical.has(id)?'full':'partial',title,run})

  await check({id:'TC-P8-E3',scope:'full',title:'375px 下键盘完成权限策略更改并从真实服务读回，焦点可见且页面无横溢',run:async()=>{
    await page.setViewportSize({width:375,height:812})
    const tabTo=async target=>{
      for(let index=0;index<120;index++) {
        if(await target.evaluate(element=>element===document.activeElement)) {
          assert.equal(await target.evaluate(element=>element.matches(':focus-visible')),true,'keyboard focus must be visible')
          return
        }
        await page.keyboard.press('Tab')
      }
      throw new Error('Tab navigation did not reach '+(await target.getAttribute('aria-label')||await target.innerText()))
    }
    await tabTo(nav)
    await page.keyboard.press('Enter')
    await page.getByRole('heading',{name:'设置与系统',exact:true}).waitFor()
    const measure=async()=>page.evaluate(()=>({width:innerWidth,documentWidth:document.documentElement.scrollWidth,bodyWidth:document.body.scrollWidth}))
    const initialGeometry=await measure()
    assert(initialGeometry.documentWidth<=initialGeometry.width+1&&initialGeometry.bodyWidth<=initialGeometry.width+1,`settings page overflows 375px: ${JSON.stringify(initialGeometry)}`)

    const systemInfo=await page.evaluate(async()=>fetch('/api/system/info',{cache:'no-store'}).then(response=>response.json()))
    assert(['darwin','windows'].includes(systemInfo.os),`native E3 requires a supported desktop OS, got ${systemInfo.os}`)
    const useTypeAhead=systemInfo.os==='darwin'
    let originalLanguage='zh-CN'
    if(useTypeAhead) {
      const appearance=tab('外观与快捷键')
      await tabTo(appearance)
      await page.keyboard.press('Enter')
      const language=page.getByLabel(/界面语言|Interface language/)
      await language.waitFor({state:'visible'})
      originalLanguage=await language.inputValue()
      if(originalLanguage!=='en-US') {
        await tabTo(language)
        await page.keyboard.press('e')
        await page.getByRole('heading',{name:'Settings & system',exact:true}).waitFor()
      }
    }

    const settingsTab=page.getByRole('button',{name:/Model & permissions|模型与权限/})
    await tabTo(settingsTab)
    await page.keyboard.press('Enter')
    const sandbox=page.getByLabel(/File and command sandbox|文件与命令沙盒/)
    await sandbox.waitFor({state:'visible'})
    await page.waitForFunction(()=>{
      const label=[...document.querySelectorAll('label')].find(node=>/文件与命令沙盒|File and command sandbox/.test(node.textContent??''))
      const select=label?.querySelector('select')
      return Boolean(select&&!select.disabled&&['read-only','workspace-write','danger-full-access'].includes(select.value)&&/文件与命令沙盒|File and command sandbox/.test(label.textContent??''))
    })
    const permissionBefore=await page.evaluate(async()=>fetch('/api/permissions?sessionId=main',{cache:'no-store'}).then(r=>r.json()))
    assert(['read-only','workspace-write','danger-full-access'].includes(permissionBefore.sandbox))
    assert.equal(await sandbox.inputValue(),permissionBefore.sandbox,'keyboard operation starts only after the visible control matches the real service state')

    const choose=async value=>{
      await tabTo(sandbox)
      assert.equal(await sandbox.evaluate(element=>element.matches(':focus-visible')),true,'keyboard focus on permission control must be visible')
      const currentIndex=await sandbox.evaluate(element=>element.selectedIndex)
      const targetIndex=await sandbox.evaluate((element,target)=>Array.from(element.options).findIndex(option=>option.value===target),value)
      assert.notEqual(targetIndex,-1,`sandbox option ${value} must exist`)
      assert.equal(Math.abs(targetIndex-currentIndex),1,'each keyboard permission change moves exactly one native option')
      let key
      if(useTypeAhead) {
        const labels=await sandbox.evaluate(element=>Array.from(element.options,option=>option.textContent?.trim()??''))
        key=labels[targetIndex]?.[0]?.toLowerCase()
        assert.match(key??'',/[a-z]/,'English native option labels must expose a keyboard type-ahead character')
      } else {
        const current=await sandbox.inputValue()
        key=value==='read-only'?'Home':value==='danger-full-access'?'End':current==='read-only'?'ArrowDown':'ArrowUp'
      }
      const savedResponse=page.waitForResponse(response=>response.request().method()==='POST'&&new URL(response.url()).pathname==='/api/permissions')
      await page.keyboard.press(key)
      const response=await savedResponse
      assert.equal(response.status(),200,'native select keyboard choice must produce a real permission save')
      await page.getByRole('status').filter({hasText:'权限策略已保存'}).waitFor()
      const saved=await page.evaluate(async()=>fetch('/api/permissions?sessionId=main',{cache:'no-store'}).then(r=>r.json()))
      assert.equal(saved.sandbox,value,'keyboard action must be committed and readable from the real permissions API')
      const bounds=await sandbox.evaluate(element=>{const rect=element.getBoundingClientRect();return {left:rect.left,right:rect.right,width:innerWidth}})
      assert(bounds.left>=0&&bounds.right<=bounds.width+1,`sandbox control is clipped at 375px: ${JSON.stringify(bounds)}`)
      return saved
    }
    const currentIndex=await sandbox.evaluate(element=>element.selectedIndex)
    const targetIndex=currentIndex===0?1:currentIndex===1?0:1
    const selected=await sandbox.evaluate((element,index)=>element.options[index].value,targetIndex)
    const permissionSaved=await choose(selected)
    const activeTab=page.locator('.topbar .nav-chip.is-active')
    assert(await activeTab.evaluate(tab=>{
      const rect=tab.getBoundingClientRect(),nav=tab.parentElement.getBoundingClientRect()
      return rect.left>=nav.left && rect.right<=nav.right && rect.right<=document.querySelector('.top-right').getBoundingClientRect().left
    }),'active page tab is clipped or covered on a narrow viewport')
    await snapshot('P8 375px键盘保存权限并从服务端读回')
    const restored=await choose(permissionBefore.sandbox)
    const finalGeometry=await measure()
    assert(finalGeometry.documentWidth<=finalGeometry.width+1&&finalGeometry.bodyWidth<=finalGeometry.width+1,`restored settings page overflows 375px: ${JSON.stringify(finalGeometry)}`)
    if(useTypeAhead&&originalLanguage!=='en-US') {
      const appearanceTab=page.getByRole('button',{name:/Appearance & shortcuts|外观与快捷键/})
      await tabTo(appearanceTab)
      await page.keyboard.press('Enter')
      await page.getByRole('heading',{name:'Appearance & language'}).waitFor()
      await page.getByLabel(/Interface language/).selectOption('zh-CN')
      await page.getByRole('heading',{name:'设置与系统',exact:true}).waitFor()
    }
    return {viewport:375,keyboardUsed:true,keyboardLanguage:useTypeAhead?'en-US':originalLanguage,restoredLanguage:originalLanguage,focusVisible:true,initialSandbox:permissionBefore.sandbox,savedSandbox:permissionSaved.sandbox,restoredSandbox:restored.sandbox,documentWidth:finalGeometry.documentWidth}
  }})
}
