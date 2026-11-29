import assert from 'node:assert/strict'

// These short checks establish user-visible baselines. They never sign a whole product AC.
export async function run({domain,page,check,snapshot}) {
  const buttons = (name) => page.getByRole('button', {name,exact:true})
  async function newChild() {
    await buttons('新建会话').first().click()
    const active = page.locator('.session-row.is-active:not([data-session-id="main"])')
    await active.waitFor()
    return active.getAttribute('data-session-id')
  }
  async function send(text) {
    const input = page.getByRole('textbox',{name:'消息输入框'})
    await input.fill(text)
    await input.press('Enter')
    await page.locator('.conversation-scroll .from-user').filter({hasText:text}).first().waitFor()
  }
  if (domain === 'p1') {
    await check({id:'entry-p1',title:'在子会话发送与接收回复',scope:'probe',run:async()=>{
      const child = await newChild()
      await send('你好，五域验收请确认子会话可以接收回复。')
      const reply = page.locator('.conversation-scroll [data-session-id="'+child+'"].from-agent').first()
      await reply.waitFor()
      await snapshot('子会话回复')
      return {child, reply:(await reply.innerText()).slice(0,180)}
    }})
  } else if (domain === 'p2') {
    await check({id:'entry-p2',title:'在子会话确认三步任务并看到终态',scope:'probe',run:async()=>{
      const child = await newChild()
      await send('请完成预算核对报告，请按以下三步办理：1. 整理预算与报销记录 2. 核对金额差额及凭证 3. 汇总核对结果和待查事项。')
      const plan = page.locator('.msg-plan-card[data-status="pending"]').first()
      await plan.waitFor()
      const complexity = await plan.getAttribute('data-complexity')
      assert.equal(complexity,'C2')
      await snapshot('任务待确认')
      await plan.getByRole('button',{name:'确认执行'}).click()
      await page.locator('.conversation-scroll .msg').filter({hasText:'任务结束'}).last().waitFor({timeout:30000})
      await page.locator('.insp-rail button[data-tab="tasks"]').click()
      const card = page.locator('button.task-card').filter({hasText:'已完成'}).first()
      await card.waitFor()
      await snapshot('任务终态')
      return {child, complexity, card:await card.innerText()}
    }})
  } else if (domain === 'p3') {
    await check({id:'entry-p3',title:'从对话进入工作台并返回',scope:'probe',run:async()=>{
      const nav=page.getByRole('navigation',{name:'页面'})
      await nav.getByRole('button',{name:'工作台'}).click()
      await page.getByRole('heading',{name:'工作台',exact:true}).waitFor()
      await snapshot('工作台')
      await nav.getByRole('button',{name:'对话'}).click()
      await page.getByRole('textbox',{name:'消息输入框'}).waitFor()
    }})
  } else {
    const name=domain==='p4'?'文件':'记忆'
    await check({id:'entry-'+domain,title:'通过产品导航打开'+name,scope:'probe',run:async()=>{
      const button=page.getByRole('button',{name:new RegExp(name)}).or(page.getByRole('link',{name:new RegExp(name)}))
      const entries=await page.getByRole('navigation',{name:'页面'}).getByRole('button').allTextContents()
      if (domain==='p4' && await page.locator('.insp-rail button[data-tab="deliverables"]').count()) {
        await page.locator('.insp-rail button[data-tab="deliverables"]').click()
        await page.getByRole('tab',{name:'文件',exact:true}).click()
        await page.getByRole('combobox',{name:'文件来源'}).waitFor()
      } else {
        assert(await button.count(), '页面中没有'+name+'入口；主要导航为 '+entries.join(' / '))
        await button.first().click()
        await page.getByRole('heading',{name:new RegExp(name)}).or(page.getByRole('dialog',{name:new RegExp(name)})).first().waitFor()
      }
      await snapshot(name+'页面')
      return {entries}
    }})
  }
}
