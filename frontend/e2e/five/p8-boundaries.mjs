import assert from 'node:assert/strict'
import {readFile} from 'node:fs/promises'

export async function run({page,baseURL,check,snapshot,out}) {
  const nav=page.getByRole('button',{name:'设置与系统',exact:true})
  const refresh=page.getByRole('button',{name:'刷新状态',exact:true})
  const loading=page.getByText('正在读取设置与运行状态…',{exact:true})
  const state=page.locator('.system-alert[role="alert"]')
  const section=name=>page.getByRole('button',{name,exact:true})
  const card=label=>page.locator('.system-card').filter({
    has:page.getByRole('heading',{name:label,exact:true}),
  })
  const byPath=(path,method='GET')=>request=>request.method()===method && new URL(request.url()).pathname===path
  const read=async path=>{
    const response=await page.request.get(baseURL+path)
    assert.equal(response.status(),200,path)
    return response.json()
  }
  const enter=async name=>{
    await nav.click()
    await section(name).click()
    await refresh.waitFor()
    await loading.waitFor({state:'hidden'})
  }
  const statusFor=code=>new RegExp('请求失败[（(]'+code+'[）)]|没有权限|权限不足|无权')
  async function controlled(match,response,action,observe) {
    const matcher=url=>url.pathname===match.path
    const handler=route=>match.accepts(route.request())?route.fulfill(response):route.continue()
    await page.route(matcher,handler)
    try {
      const completed=page.waitForResponse(result=>match.accepts(result.request()) && result.status()===response.status)
      await Promise.all([completed,action()])
      return await observe()
    } finally { await page.unroute(matcher,handler) }
  }
  async function holdRead(path,observe) {
    let release
    const pending=new Promise(resolve=>{release=resolve})
    const matcher=url=>url.pathname===path
    const gate=async route=>{await pending;await route.continue()}
    await page.route(matcher,gate)
    const completed=page.waitForResponse(result=>matcher(new URL(result.url())) && result.request().method()==='GET')
    try {
      await refresh.click()
      await loading.waitFor()
      await observe()
    } finally {
      release()
      try { await completed } finally { await page.unroute(matcher,gate) }
      await loading.waitFor({state:'hidden'})
    }
  }
  const request=(path,method)=>({path,accepts:byPath(path,method)})
  async function restoreState(assertReady) {
    await state.getByRole('button',{name:'重试',exact:true}).click()
    await state.waitFor({state:'hidden'})
    await loading.waitFor({state:'hidden'})
    await assertReady()
  }
  function complete(observed,problems) {
    if(problems.length) {
      const error=new Error(problems.join('。'))
      error.observed=observed
      throw error
    }
    return observed
  }
  await check({id:'AC-SYS-001-02',scope:'full',title:'本机安全信息加载、空值、500、403 均可见，重试只还原真实边界',run:async()=>{
    await enter('安全与备份')
    const path='/api/system/info'
    const original=await read(path)
    const security=card('本机访问边界')
    const observed={statuses:[],original:{localOnly:original.localOnly,listen:original.listenAddress}}
    const problems=[]
    await holdRead(path,async()=>{
      assert.equal(await security.count(),0)
      await snapshot('延迟本机信息时仅显示读取状态')
    })
    await controlled(request(path),{status:200,json:{}},()=>refresh.click(),async()=>{
      await loading.waitFor({state:'hidden'})
      await security.waitFor()
      const empty=await security.innerText()
      observed.empty=empty
      if (/令牌已配置|仅本机访问/.test(empty)) problems.push('空安全对象显示了没有证据的访问方式')
      assert.match(empty,/服务监听[：:]\s*(未知|读取失败)|暂无数据|暂不可用/)
      assert.match(empty,/访问状态未知|读取失败|暂无数据|暂不可用/)
      await snapshot('本机信息返回空对象时的真实提示')
    })
    for(const code of [500,403]){
      await controlled(request(path),{status:code,json:{code:'qa_status'}},()=>refresh.click(),async()=>{
        const alert=state.filter({hasText:statusFor(code)})
        await alert.waitFor()
        observed.statuses.push(code)
        await snapshot('本机信息 '+code+' 有可见恢复出口')
      })
      await restoreState(()=>security.getByText('服务监听：'+original.listenAddress,{exact:true}).waitFor())
    }
    const after=await read(path)
    assert.equal(after.listenAddress,original.listenAddress)
    assert.equal(after.localOnly,original.localOnly)
    return complete(observed,problems)
  }})
  await check({id:'AC-SYS-002-02',scope:'full',title:'权限加载、空响应及读取失败时不可伪造授权，重试恢复原作用域和真实策略',run:async()=>{
    await enter('模型与权限')
    const path='/api/permissions'
    const endpoint=path+'?sessionId=main'
    const before=await read(endpoint)
    const sandbox=page.getByLabel('文件与命令沙盒')
    const approval=page.getByLabel('操作审批')
    const scope=card('权限·沙盒·审批')
    const localError=scope.getByRole('alert')
    const observed={before,statuses:[]}
    const problems=[]
    await holdRead(path,async()=>{
      assert.equal(await sandbox.count(),0)
      await snapshot('权限未返回前不展示任何可修改的假策略')
    })
    await controlled(request(path),{status:200,json:{}},()=>refresh.click(),async()=>{
      await loading.waitFor({state:'hidden'})
      const empty={sandbox:await sandbox.inputValue(),approval:await approval.inputValue(),
        editable:await sandbox.isEnabled() || await approval.isEnabled()}
      observed.empty=empty
      if(empty.editable || empty.sandbox || empty.approval) problems.push('权限空对象保留了可编辑或默认填充的授权')
      await snapshot('作用会话权限为空时的状态')
    })
    await refresh.click()
    await loading.waitFor({state:'hidden'})
    for(const code of [500,403]){
      await controlled(request(path),{status:code,json:{code:'qa_status'}},()=>refresh.click(),async()=>{
        const alert=localError.filter({hasText:statusFor(code)})
        await alert.waitFor()
        await loading.waitFor({state:'hidden'})
        await sandbox.waitFor()
        const writable=await sandbox.isEnabled() || await approval.isEnabled()
        assert.equal(await state.count(),0,'权限读取失败只在权限区域显示')
        assert.equal(await page.getByText('权限策略已保存',{exact:true}).count(),0)
        assert.equal(await sandbox.inputValue(),'')
        assert.equal(await approval.inputValue(),'')
        observed.statuses.push({code,writable,error:await alert.innerText()})
        if(writable) problems.push('权限读取 '+code+' 后仍可修改旧的授权选项')
        await snapshot('权限读取 '+code+' 后的真实控件')
      })
      const [response]=await Promise.all([
        page.waitForResponse(r=>r.request().method()==='GET' && r.url()===baseURL+endpoint),
        localError.getByRole('button',{name:'重试读取权限',exact:true}).click(),
      ])
      assert.equal(response.status(),200)
      assert.deepEqual(await response.json(),before)
      await localError.waitFor({state:'hidden'})
      assert.equal(await sandbox.inputValue(),before.sandbox??before.mode)
      assert.equal(await approval.inputValue(),before.approval??before.policy)
      assert.equal(await sandbox.isEnabled(),true)
      assert.equal(await approval.isEnabled(),true)
      assert.equal(await page.getByText('权限策略已保存',{exact:true}).count(),0)
      await snapshot('权限读取 '+code+' 后在原会话重试恢复')
    }
    assert.deepEqual(await read(endpoint),before)
    assert.equal(await page.getByLabel('作用会话').inputValue(),'main')
    return complete(observed,problems)
  }})
  await check({id:'AC-SYS-004-02',scope:'full',title:'空备份、读取中、恢复失败及权限不足可见，重试成功后可取消且只留一份原备份',run:async()=>{
    await enter('数据与能力')
    const list='/api/system/backups'
    const empty=page.getByText('暂无已保存备份',{exact:true})
    await empty.waitFor()
    assert.equal((await read(list)).backups.length,0)
    await snapshot('刚启动时已经读取实际空备份清单')
    await holdRead(list,async()=>{
      assert.equal(await page.getByRole('button',{name:'恢复',exact:true}).count(),0)
      await snapshot('备份清单在途时不提供不存在的恢复项')
    })
    const created=page.waitForResponse(res=>byPath(list,'POST')(res.request()) && res.status()===201)
    const [response]=await Promise.all([created,page.getByRole('button',{name:'立即备份',exact:true}).click()])
    const {backup}=await response.json()
    assert(backup.id)
    const entry=page.locator('.backup-row').filter({hasText:backup.id})
    const restore=page.getByRole('dialog').getByRole('button',{name:'确认暂存恢复',exact:true})
    const path=list+'/'+backup.id+'/restore'
    const statuses=[]
    for(const code of [500,403]){
      await entry.getByRole('button',{name:'恢复',exact:true}).click()
      await controlled(request(path,'POST'),{status:code,json:{code:'qa_status'}},()=>restore.click(),async()=>{
        await state.filter({hasText:statusFor(code)}).waitFor()
        assert.equal(await page.locator('.pending-restore').count(),0)
        const check=await read(list)
        assert.deepEqual(check.backups.map(item=>item.id),[backup.id])
        assert(!check.pending)
        statuses.push(code)
        await snapshot('恢复遭遇 '+code+' 且未更改原备份')
      })
      await page.getByRole('dialog').getByRole('button',{name:'返回',exact:true}).click()
    }
    await entry.getByRole('button',{name:'恢复',exact:true}).click()
    await restore.click()
    await page.getByText('有一项恢复等待重启',{exact:true}).waitFor()
    assert.equal((await read(list)).pending.id,backup.id)
    await page.getByRole('button',{name:'取消暂存',exact:true}).click()
    await page.locator('.pending-restore').waitFor({state:'hidden'})
    const final=await read(list)
    assert(!final.pending)
    assert.deepEqual(final.backups.map(item=>item.id),[backup.id])
    await snapshot('重试并取消后只有原来的一份真实备份')
    return {backup:backup.id,statuses,canceled:true,retainedBackups:final.backups.length}
  }})
  await check({id:'AC-SYS-006-02',scope:'full',title:'安装包加载、不可用、500和403都不会产生下载，重试只生成一个真实校验包',run:async()=>{
    await enter('运维与安装')
    const path='/api/system/package'
    const installation=card('安装·升级·便携包')
    const download=installation.getByRole('button',{name:'下载校验版便携包',exact:true})
    const available=(await read(path)).package
    assert(available.available)
    let downloads=0
    const watch=()=>downloads++
    page.on('download',watch)
    try {
      await holdRead(path,async()=>{
        assert.equal(await download.count(),0)
        await snapshot('读取安装包信息时没有假下载按钮')
      })
      await controlled(request(path),{status:200,json:{package:{...available,available:false,filename:'',size:0,downloadUrl:'',reason:'当前平台没有可用包'}}},()=>refresh.click(),async()=>{
        await loading.waitFor({state:'hidden'})
        await installation.getByText('当前平台没有可用包',{exact:true}).waitFor()
        assert.equal(await download.count(),0)
        await snapshot('没有可用安装包时显示原因')
      })
      for(const code of [500,403]){
        await controlled(request(path),{status:code,json:{code:'qa_status'}},()=>refresh.click(),async()=>{
          await installation.getByText(new RegExp('安装包证据读取失败.*'+code)).waitFor()
          assert.equal(await download.count(),0)
          await snapshot('安装包读取 '+code+' 后没有假下载入口')
        })
      }
      assert.equal(downloads,0)
      await refresh.click()
      await download.waitFor()
      const result=page.waitForEvent('download')
      await download.click()
      const file=await result
      assert.equal(file.suggestedFilename(),available.filename)
      const bytes=await readFile(await file.path())
      assert.equal(bytes[0],0x50)
      assert.equal(bytes[1],0x4b)
      assert.equal(downloads,1)
      await file.saveAs(out+'/'+available.filename)
      await snapshot('重新读取后单次下载带回真实便携 ZIP')
      return {filename:available.filename,bytes:bytes.length,downloads}
    } finally { page.off('download',watch) }
  }})
}
