import assert from 'node:assert/strict'

export async function run({page,baseURL,check,snapshot}) {
  await check({id:'AC-TOOL-002-02',scope:'full',title:'真实审批队列的空态、读取中、500与403可辨，重试恢复同一待办且只决策一次',run:async()=>{
    const approvalPath='/api/approvals'
    const open=page.getByRole('button',{name:'工具与能力',exact:true})
    const toolbar=page.locator('.page-workbench[aria-label="工具与能力"]')
    const refresh=toolbar.getByRole('button',{name:'刷新',exact:true})
    const approvals=page.locator('.system-card').filter({has:page.getByRole('heading',{name:/^待审批/})})
    const knownEmpty=approvals.getByText('当前会话没有待处理审批。',{exact:true})
    const failure=toolbar.getByRole('alert')
    const matchURL=url=>url.pathname===approvalPath
    const updates=async(method,url,status,data)=>{
      const response=await page.request.fetch(baseURL+url,{method,...(data?{data}:{})})
      assert.equal(response.status(),status,method+' '+url+' '+await response.text())
      return response.json()
    }
    const getApprovals=async()=>(await updates('GET',approvalPath+'?sessionId=main',200)).approvals
    const observed={failedReads:[]}
    const problems=[]
    await open.click()
    await refresh.waitFor()
    const loaded=page.waitForResponse(res=>matchURL(new URL(res.url())) && res.status()===200 &&
      res.request().method()==='GET')
    await Promise.all([loaded,refresh.click()])
    await knownEmpty.waitFor()
    assert.equal((await getApprovals()).length,0)
    await snapshot('实际新会话审批队列为空')
    let release
    const pending=new Promise(resolve=>{release=resolve})
    const hold=async route=>{await pending;await route.continue()}
    await page.route(matchURL,hold)
    const completed=page.waitForResponse(result=>matchURL(new URL(result.url())) && result.request().method()==='GET')
    try {
      await refresh.click()
      await toolbar.getByText('正在读取本机能力清单…',{exact:true}).waitFor()
      observed.loadingShowsEmpty=await knownEmpty.isVisible()
      if(observed.loadingShowsEmpty) problems.push('审批请求仍在途时把队列显示为空')
      await snapshot('审批读取中时的真实队列状态')
    } finally {
      release()
      try { await completed } finally { await page.unroute(matchURL,hold) }
      await toolbar.getByText('正在读取本机能力清单…',{exact:true}).waitFor({state:'hidden'})
    }
    await updates('PUT','/api/capabilities/mcp/acceptance-echo',200,{enabled:true})
    await updates('POST','/api/capabilities/mcp/acceptance-echo/check',200)
    const tool='mcp.acceptance-echo.echo'
    const caption='审批边界重试已验证'
    const pendingAction=await updates('POST','/api/capabilities/'+tool+'/run',202,{sessionId:'main',arguments:{message:caption}})
    const approvalId=pendingAction.approvalId
    assert(approvalId)
    const rendered=approvals.locator('.approval-card').filter({hasText:caption})
    await refresh.click()
    await rendered.waitFor()
    const once=rendered.getByRole('button',{name:'仅本次允许',exact:true})
    assert.equal(await once.isEnabled(),true)
    for(const code of [500,403]){
      const simulate=route=>route.fulfill({status:code,json:{code:'qa_status'}})
      await page.route(matchURL,simulate)
      try {
        const failed=page.waitForResponse(response=>matchURL(new URL(response.url())) && response.status()===code)
        await Promise.all([failed,refresh.click()])
        await failure.filter({hasText:new RegExp(String(code)+'|权限不足|无权')}).waitFor()
        await toolbar.getByText('正在读取本机能力清单…',{exact:true}).waitFor({state:'hidden'})
        const canDecide=await once.count()>0 && await once.isEnabled()
        observed.failedReads.push({status:code,canDecide,fakeEmpty:await knownEmpty.isVisible()})
        if(canDecide || await knownEmpty.isVisible()) problems.push('审批读取 '+code+' 后留有旧审批动作或错误空态')
        assert.deepEqual((await getApprovals()).map(item=>[item.id,item.status]),[[approvalId,'pending']])
        await snapshot('审批查询故障 '+code+' 时的实际错误与队列')
      } finally { await page.unroute(matchURL,simulate) }
      await refresh.click()
      await rendered.waitFor()
      await failure.waitFor({state:'hidden'})
      assert.equal(await rendered.count(),1)
    }
    const decision=page.waitForResponse(response=>response.request().method()==='POST' &&
      new URL(response.url()).pathname===approvalPath+'/'+approvalId)
    const [denial]=await Promise.all([decision,rendered.getByRole('button',{name:'拒绝',exact:true}).click()])
    assert.equal(denial.status(),200)
    await rendered.waitFor({state:'hidden'})
    await knownEmpty.waitFor()
    const history=await getApprovals()
    assert.deepEqual(history.map(item=>[item.id,item.tool,item.status]),[[approvalId,tool,'denied']])
    await snapshot('恢复同一审批并决策后只有一条对应历史')
    Object.assign(observed,{approvalId,tool,historyRows:history.length})
    if(problems.length){
      const error=new Error(problems.join('。'))
      error.observed=observed
      throw error
    }
    return observed
  }})
}
