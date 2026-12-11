import assert from 'node:assert/strict'

export async function run({page,baseURL,check,snapshot}) {
  const path='/api/system/info'
  const matches=url=>url.pathname===path
  const infoResponse=response=>matches(new URL(response.url())) && response.request().method()==='GET'
  const button=(name,scope=page)=>scope.getByRole('button',{name,exact:true})
  const about=page.locator('.system-card').filter({has:page.getByRole('heading',{name:'关于司墨',exact:true})})
  const version=about.locator('strong')
  const shortcuts=page.getByRole('heading',{name:'快捷键',exact:true})
  const loading=page.getByText('正在读取设置与运行状态…',{exact:true})
  const alert=page.locator('.system-alert[role="alert"]')
  const refresh=()=>button('刷新状态').click()
  const navigate=async()=>{
    await button('设置与系统').click()
    await button('外观与快捷键').click()
  }
  const respond=async action=>{
    const [response]=await Promise.all([page.waitForResponse(infoResponse),action()])
    return response
  }
  const restored=async expected=>{
    await version.getByText(expected,{exact:true}).waitFor()
    await shortcuts.waitFor()
    assert.equal(await about.count(),1)
    assert.equal(await version.count(),1)
    assert.equal(await alert.count(),0)
  }

  await check({id:'AC-SET-005-02',scope:'full',title:'快捷键与关于页区分等待、空版本、服务失败和无权读取，重试与回访只显示本机版本',run:async()=>{
    const baseline=await page.request.get(baseURL+path)
    assert.equal(baseline.status(),200)
    const info=await baseline.json()
    assert(info.version)
    await navigate()
    await restored(info.version)
    let release
    const waiting=new Promise(resolve=>{release=resolve})
    const hold=async route=>{
      await waiting
      await route.continue()
    }
    await page.route(matches,hold)
    const received=page.waitForResponse(infoResponse)
    try {
      await Promise.all([page.waitForRequest(req=>matches(new URL(req.url())) && req.method()==='GET'),refresh()])
      await loading.waitFor()
      assert.equal(await version.count(),0)
      await snapshot('关于页的真实版本请求尚未完成时有加载状态')
    } finally {
      release()
      try {assert.equal((await received).status(),200)} finally {await page.unroute(matches,hold)}
    }
    await restored(info.version)
    const boundaries=[]
    const problems=[]
    for(const status of [200,500,403]) {
      const fail=route=>route.fulfill({status,json:status===200?{}:{code:'qa_version_status'}})
      await page.route(matches,fail)
      try {
        assert.equal((await respond(refresh)).status(),status)
        await loading.waitFor({state:'hidden'})
        const expected=status===200?/系统信息服务未返回有效状态/:new RegExp('请求失败[（(]'+status+'[）)]|没有权限|权限不足|无权')
        await alert.filter({hasText:expected}).waitFor()
        assert.equal(await about.getByText(info.version,{exact:true}).count(),0)
        const shown=await version.allTextContents()
        if(shown.length!==1 || !/不可用|读取失败/.test(shown[0]))
          problems.push('版本请求结束后没有明确的不可用状态（'+status+'）')
        boundaries.push({status,shown,alert:await alert.innerText()})
        await snapshot('版本边界 '+status+' 的关于界面与可见反馈')
      } finally { await page.unroute(matches,fail) }
      const response=await respond(()=>button('重试',alert).click())
      assert.equal(response.status(),200)
      assert.deepEqual(await response.json(),info)
      await restored(info.version)
      await snapshot('点击重试后恢复同一原生服务版本')
    }
    await button('模型与权限').click()
    assert.equal(await version.count(),0)
    await button('外观与快捷键').click()
    await restored(info.version)
    await snapshot('离开并返回后只有一份真实版本与快捷键页')
    const observed={reportedVersion:info.version,boundaries,uniqueVersion:true}
    if(problems.length) {
      const error=new Error(problems.join('。'))
      error.observed=observed
      throw error
    }
    return observed
  }})
}
