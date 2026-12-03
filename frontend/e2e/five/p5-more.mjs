import assert from 'node:assert/strict'

// The default isolated site can serve a genuine permission error on a request
// outside its configured origin. The remaining reads use the allowed origin.
export async function run({page,context,check,snapshot}) {
  const gallery=target=>target.getByRole('dialog',{name:'记忆'})
  const button=(target,name)=>target.getByRole('button',{name,exact:true})
  const open=async(target,tab)=>{
    const modal=gallery(target)
    if(!await modal.isVisible()) await button(target,'记忆').click()
    await button(modal,tab).click()
    if(tab==='召回') {
      await modal.getByLabel('召回问题').fill('尚未保存P5空数据记录')
      await button(modal,'查询召回').click()
    }
    return modal
  }
  const close=async target=>{
    const modal=gallery(target)
    if(await modal.isVisible()) await button(modal,'关闭记忆').click()
  }
  const content=modal=>modal.locator('.memory-content')
  const text=async modal=>(await content(modal).innerText()).trim()
  const loading=modal=>modal.getByText('正在读取记忆…',{exact:true}).first()
  const entries=[
    {id:'001',tab:'条目',empty:'暂无记忆条目。可在对话中告诉司墨要记住的内容。',denied:'/api/memory/items'},
    {id:'002',tab:'实体与关系',empty:'该实体暂无关系。',denied:'/api/memory/entities'},
    {id:'003',tab:'争议',empty:'暂无争议记录。',denied:'/api/memory/conflicts'},
    {id:'004',tab:'召回',empty:'没有召回匹配记忆。',denied:'/api/memory/recall'},
    {id:'005',tab:'向量与巩固',empty:'本会话暂无巩固记录。',denied:'/api/memory/consolidation'},
    {id:'006',tab:'迁移与索引',empty:'尚无记录',denied:'/api/memory/maintenance'},
  ]
  const cdp=await context.newCDPSession(page)
  // Use Chromium's transport settings, keeping application data and HTTP responses real.
  const network=async(latency=0)=>cdp.send('Network.emulateNetworkConditions',{
    offline:false,latency,downloadThroughput:-1,uploadThroughput:-1,
  })
  try {
    await cdp.send('Network.enable')
    for(const scenario of entries) {
      await check({id:'AC-MEM-'+scenario.id+'-02',title:scenario.tab+'空态、加载、断网和恢复后的数据一致性',
        scope:'full',run:async()=>{
          await close(page)
          const modal=await open(page,scenario.tab)
          await modal.getByText(scenario.empty,{exact:true}).waitFor()
          // Entity queries are independent, and must both have settled before comparison.
          if(scenario.id==='002') await modal.getByText('该实体在此视角和层级暂无摘要。').waitFor()
          if(scenario.id==='006') {
            assert.equal(await modal.getByText('当前条目',{exact:true}).locator('xpath=following-sibling::dd[1]').innerText(),'0')
            assert.equal(await modal.getByText('待索引条目',{exact:true}).locator('xpath=following-sibling::dd[1]').innerText(),'0')
          }
          const before=await text(modal)
          await snapshot(scenario.tab+'空数据')
          await close(page)
          await network(1000)
          try {
            await open(page,scenario.tab)
            await loading(modal).waitFor()
            await snapshot(scenario.tab+'真实网络限速加载')
          } finally { await network() }
          await modal.getByText(scenario.empty,{exact:true}).waitFor()
          await close(page)
          try {
            await context.setOffline(true)
            await open(page,scenario.tab)
            await modal.getByRole('alert').first().waitFor()
            await snapshot(scenario.tab+'无连接错误')
          } finally { await context.setOffline(false) }
          const attempts=modal.getByRole('button',{name:'重试'})
          const count=await attempts.count()
          assert.ok(count>0)
          for(let i=0;i<count;i++) await attempts.first().click()
          await modal.getByText(scenario.empty,{exact:true}).waitFor()
          if(scenario.id==='002') await modal.getByText('该实体在此视角和层级暂无摘要。').waitFor()
          assert.equal(await text(modal),before)
          let denial, serverCode, wireError
          await close(page)
          const matched=url=>url.pathname===scenario.denied
          async function protectedRead(route) {
            try {
              const actual=await route.fetch({headers:{...await route.request().allHeaders(),origin:'http://acceptance.invalid'}})
              serverCode=(await actual.json()).code
              await route.fulfill({response:actual})
            } catch (cause) {
              wireError=String(cause)
              await route.abort().catch(()=>{})
            }
          }
          await page.route(matched,protectedRead)
          try {
            const observedResponse=page.waitForResponse(response=>matched(new URL(response.url())),{timeout:6000}).catch(()=>null)
            const deniedModal=await open(page,scenario.tab)
            const realResponse=await observedResponse
            assert(!wireError,wireError)
            assert(realResponse,'浏览器没有收到生产端点响应')
            const code=(await realResponse).status()
            assert.equal(code,403,'应用程序必须确实拒绝访问')
            assert.equal(serverCode,'origin_denied')
            const denied=deniedModal.getByRole('alert').filter({hasText:'没有权限访问这项记忆数据。'})
            await denied.waitFor()
            assert.equal(await denied.getByText(scenario.empty,{exact:true}).count(),0)
            await snapshot(scenario.tab+'实际权限不足反馈')
            denial={actualHTTPStatus:code,serverCode,feedback:await denied.innerText()}
          } finally {
            await page.unroute(matched,protectedRead)
          }
          await modal.getByRole('alert').filter({hasText:'没有权限访问这项记忆数据。'}).getByRole('button',{name:'重试'}).click()
          await modal.getByText(scenario.empty,{exact:true}).waitFor()
          if(scenario.id==='002') await modal.getByText('该实体在此视角和层级暂无摘要。').waitFor()
          assert.equal(await text(modal),before)
          await snapshot(scenario.tab+'授权本机重新读取')
          return {before,after:await text(modal),denial:denial??null}
        }})
    }
    if(process.env.SIMO_P5_COMPARE_RECALL_BASE_URL) {
      const alternative=new URL(process.env.SIMO_P5_COMPARE_RECALL_BASE_URL)
      assert.ok(['127.0.0.1','localhost','[::1]'].includes(alternative.hostname))
      assert.notEqual(alternative.origin,new URL(page.url()).origin)
      await check({id:'AC-MEM-004-01',scope:'full',title:'R1 与 R2 均从正常对话中检索两条事实，显示引用和可核对的相关性排序',run:async()=>{
        const comparison=await context.newPage()
        const results=[]
        const marker='harbor'+Date.now().toString(36)
        const strong=marker+' 紫藤交接'
        const weak=marker+' 接收备忘'
        try {
          await comparison.goto(alternative.href,{waitUntil:'domcontentloaded'})
          for(const target of [page,comparison]) {
            await close(target)
            await target.locator('aside.inspector[data-session="main"]').waitFor()
            await button(target,'新建会话').first().click()
            const selected=target.locator('.session-row[aria-current="page"]:not([data-session-id="main"])')
            await selected.waitFor()
            const session=await selected.getAttribute('data-session-id')
            await target.locator('aside.inspector[data-session="'+session+'"]').waitFor()
            const messages=target.locator('.conversation-scroll [data-session-id="'+session+'"]')
            for(const prompt of ['记住：我的项目代号是 '+strong+'。','记住：我的项目名称是 '+weak+'。']) {
              const replies=messages.and(target.locator('.from-agent'))
              const count=await replies.count()
              await target.getByLabel('消息输入框').fill(prompt)
              await button(target,'发送').click()
              await messages.and(target.locator('.from-user')).filter({hasText:prompt}).waitFor()
              await replies.nth(count).waitFor()
            }
            await button(target,'记忆').click()
            const modal=gallery(target)
            await button(modal,'召回').click()
            await modal.getByLabel('召回问题').fill(strong)
            await button(modal,'查询召回').click()
            const modeText=await modal.getByText(/召回模式 R[12]/).innerText()
            const mode=modeText.match(/R[12]/)[0]
            const ranking=modal.getByRole('list',{name:'按分数排序的召回结果'})
            await ranking.getByRole('listitem').filter({hasText:weak}).waitFor()
            const rows=await ranking.getByRole('listitem').allInnerTexts()
            const scores=rows.map(row=>{
              assert.match(row,/来源 \[mem:[^\]]+@\d+\]/)
              const match=row.match(/召回分数 ([\d.]+)/)
              assert.ok(match,'页面应提供真实召回分数')
              return Number(match[1])
            })
            assert.ok(scores.every((score,i)=>i===0||scores[i-1]>=score))
            const exact=rows.findIndex(row=>row.includes(strong))
            const partial=rows.findIndex(row=>row.includes(weak))
            assert.ok(exact>=0 && partial>exact && scores[exact]>scores[partial])
            await snapshot(mode+'召回排序与两条来源',target)
            results.push({mode,rows})
          }
          assert.deepEqual(results.map(result=>result.mode).sort(),['R1','R2'])
          return {results}
        } finally { await comparison.close() }
      }})
    }
  } finally {
    await network().catch(()=>{})
    await cdp.detach()
  }
}
