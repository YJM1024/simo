import assert from 'node:assert/strict'
import {readFileSync,writeFileSync} from 'node:fs'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'

export async function run({page,check,snapshot}) {
  const home=process.env.SIMO_HOME
  assert(home && path.basename(home).startsWith('simo-five-p1-persistence-'),'isolated.mjs must start this suite on its own empty home')
  const pid=Number(process.env.SIMO_TEST_SERVER_PID)
  assert(pid>1)
  const reference=path.join(home,'acceptance-session.json')
  const row=id=>page.locator('.session-row[data-session-id="'+id+'"]')
  const composer=page.getByRole('textbox',{name:'消息输入框'})
  const button=name=>page.getByRole('button',{name,exact:true})
  const readSession=id=>{
    const db=new DatabaseSync(path.join(home,'simo.db'),{readOnly:true})
    try { return {...db.prepare('SELECT id,title,archived FROM sessions WHERE id=?').get(id)} } finally {db.close()}
  }
  async function auditedAction(method,pathname,action) {
    const [response]=await Promise.all([page.waitForResponse(res=>res.request().method()===method && new URL(res.url()).pathname===pathname),action()])
    assert(response.ok())
    return Date.now()
  }
  async function capture(id,title,archived,start) {
    const state=()=>page.evaluate(id=>{
      const row=[...document.querySelectorAll('.session-row')].find(el=>el.dataset.sessionId===id)
      return {archived:row?.dataset.archived,title:row?.querySelector('.session-title')?.innerText,
        active:document.querySelector('.session-row.is-active')?.dataset.sessionId,
        disabled:document.querySelectorAll('.composer textarea:disabled').length}
    },id)
    const expected={archived:String(archived),title,active:id,disabled:archived}
    await page.waitForTimeout(Math.max(0,start+500-Date.now()))
    const visible=await state()
    assert.deepEqual(visible,expected)
    return {atMs:Date.now()-start,visible}
  }
  const method='网页操作、真实进程重启与同一隔离数据库的只读对照'
  if(process.env.SIMO_TEST_RESTART==='1') {
    await check({id:'AC-CONV-002-01',scope:'full',method,title:'同一用户会话改名归档恢复后，第二个服务进程保留原名、归档值与可编辑状态',run:async()=>{
      const first=JSON.parse(readFileSync(reference,'utf8'))
      assert.notEqual(first.pid,pid)
      assert.equal(first.steps.length,4)
      const prior=first.stored
      const now=readSession(prior.id)
      assert.deepEqual(now,prior)
      await row(prior.id).locator('.session-title').click()
      const visible=await capture(prior.id,prior.title,0,Date.now())
      await snapshot('第二个服务进程中恢复的会话与可编辑输入框')
      return {pidBefore:first.pid,pidAfter:pid,initialSteps:first.steps,before:prior,after:now,visible}
    }})
    return
  }
  await check({id:'AC-CONV-002-01',scope:'partial',method,title:'从新建到恢复逐步在五百毫秒采样列表、输入框及持久名称',run:async()=>{
    const steps=[]
    const first=await auditedAction('POST','/api/sessions',()=>button('新建会话').first().click())
    const selected=page.locator('.session-row.is-active:not([data-session-id="main"])')
    await selected.waitFor()
    const id=await selected.getAttribute('data-session-id')
    const initial=await selected.locator('.session-title').innerText()
    steps.push(await capture(id,initial,0,first))
    await composer.fill('你好，请回复收到。')
    await button('发送').click()
    await page.locator('.conversation-scroll .from-agent[data-session-id="'+id+'"] .msg-text').filter({hasText:/./}).first().waitFor()
    await selected.locator('.session-title').dblclick()
    const edit=page.getByRole('textbox',{name:'重命名会话'})
    const title='持久化复核'+Date.now().toString(36)
    await edit.fill(title)
    const renamed=await auditedAction('PATCH','/api/sessions/'+id,()=>edit.press('Enter'))
    steps.push(await capture(id,title,0,renamed))
    const show=button('显示归档')
    if(await show.getAttribute('aria-pressed')!=='true') await show.click()
    for (const [label,route,value] of [['归档','archive',1],['恢复','unarchive',0]]) {
      await row(id).getByRole('button',{name:'会话操作',exact:true}).click()
      const changed=await auditedAction('POST','/api/sessions/'+id+'/'+route,()=>row(id).getByRole('button',{name:label,exact:true}).click())
      await row(id).locator('.session-title').click()
      steps.push(await capture(id,title,value,changed))
      assert.deepEqual(readSession(id),{id,title,archived:value})
      await snapshot(label+'后同一会话与输入框')
    }
    const stored=readSession(id)
    writeFileSync(reference,JSON.stringify({pid,steps,stored}),{flag:'wx',mode:0o600})
    return {pid,steps,stored}
  }})
}
