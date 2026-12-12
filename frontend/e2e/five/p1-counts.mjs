import assert from 'node:assert/strict'
import {clickEpochMs, installDeadlineSampler} from './deadline-sample.mjs'

export async function run({page,baseURL,check,snapshot}) {
  const row=id=>page.locator('.session-row[data-session-id="'+id+'"]')
  const active=id=>row(id).and(page.locator('.is-active'))
  const box=page.getByRole('textbox',{name:'消息输入框'})
  const send=async(id,text)=>{
    const prior=page.locator('.conversation-scroll .from-agent[data-session-id="'+id+'"]')
    const remembered=await prior.count()
    await box.fill(text)
    await page.getByRole('button',{name:'发送',exact:true}).click()
    await page.locator('.conversation-scroll .from-user[data-session-id="'+id+'"]').filter({hasText:text}).waitFor()
    await prior.nth(remembered).locator('.msg-text').filter({hasText:/\S/}).waitFor()
    await page.getByRole('button',{name:'停止',exact:true}).waitFor({state:'hidden'})
  }
  await check({id:'AC-CONV-001-05',scope:'full',title:'真实主会话两条、子会话四条，切换时行内与服务端一致且总计保持六条',run:async()=>{
    await active('main').waitFor()
    await send('main','你好，统计主会话一轮。')
    const response=page.waitForResponse(result=>result.request().method()==='POST' &&
      new URL(result.url()).pathname==='/api/sessions')
    await page.getByRole('button',{name:'新建会话',exact:true}).first().click()
    const created=await response
    assert.equal(created.status(),201)
    const child=(await created.json()).session.id
    await active(child).waitFor()
    await page.locator('aside.inspector[data-session="'+child+'"]').waitFor()
    await send(child,'你好，统计子会话第一轮。')
    await send(child,'你好，统计子会话第二轮。')
    const refresh=page.waitForResponse(result=>result.status()===200 && new URL(result.url()).pathname==='/api/sessions/tree')
    await page.getByRole('button',{name:'刷新会话',exact:true}).click()
    const {sessions}=await (await refresh).json()
    const values=Object.fromEntries(sessions.map(session=>[session.id,session.messageCount??0]))
    assert.deepEqual(values,{main:2,[child]:4})
    const total=Object.values(values).reduce((sum,count)=>sum+count,0)
    const note=page.locator('.quota-note').filter({hasText:total+' 条消息'})
    for(const [id,count] of Object.entries(values)) await row(id).locator('.session-count').filter({hasText:new RegExp('^'+count+'$')}).waitFor()
    await note.waitFor()
    await page.evaluate(installDeadlineSampler)
    const changes=[]
    for(const id of ['main',child]) {
      const selector=row(id).locator('.session-title')
      const triggerEpoch=await clickEpochMs(selector)
      const deadlinePromise=page.evaluate(({triggerEpoch,id,expectedCount,total})=>window.simoDeadlineSample(
        triggerEpoch-performance.timeOrigin,500,()=>{
          const rows=[...document.querySelectorAll('.session-row')]
          const current=rows.find(item=>item.classList.contains('is-active'))
          const summary=Number(document.querySelector('.quota-note')?.textContent?.match(/(\d+) 条消息/)?.[1] ?? NaN)
          const sum=rows.reduce((value,item)=>value+Number(item.querySelector('.session-count')?.textContent ?? 0),0)
          const item=rows.find(node=>node.dataset.sessionId===id)
          return {active:current?.dataset.sessionId ?? null,count:item?.querySelector('.session-count')?.textContent?.trim() ?? null,summary,sum}
        },state=>state.active===id && state.count===String(expectedCount) && state.summary===total && state.sum===total
      ),{triggerEpoch,id,expectedCount:values[id],total})
      const [,deadline]=await Promise.all([active(id).waitFor({timeout:500}),deadlinePromise])
      assert.equal(await active(id).locator('.session-count').innerText(),String(values[id]))
      assert.match(await note.innerText(),new RegExp(total+' 条消息'))
      const elapsed=deadline.validAfterMs
      assert(elapsed!==null && elapsed<=500)
      await snapshot(id==='main'?'主会话显示两条、全局六条':'子会话显示四条、全局六条')
      changes.push({session:id,count:values[id],elapsed,deadline})
    }
    return {service:values,global:total,changes}
  }})
}
