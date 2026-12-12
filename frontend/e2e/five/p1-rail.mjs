import assert from 'node:assert/strict'
import {clickEpochMs, installDeadlineSampler} from './deadline-sample.mjs'

export async function run({page,check,snapshot}) {
  const pane=page.getByRole('complementary',{name:'会话右栏'})
  const nav=pane.getByRole('navigation',{name:'右栏导航'})
  const input=page.getByRole('textbox',{name:'消息输入框'})
  const sel=page.locator('.session-row.is-active:not([data-session-id="main"])')
  let id, task
  await check({id:'AC-CONV-009-01',title:'确认一项工作后消息卡与当前会话计数增加一',scope:'full',run:async()=>{
    await page.getByRole('button',{name:'新建会话',exact:true}).first().click()
    await sel.waitFor()
    id=await sel.getAttribute('data-session-id')
    await page.locator('aside.inspector[data-session="'+id+'"]').waitFor()
    await input.fill('请按三步完成独立走查：1. 整理已有记录 2. 对照工作安排 3. 汇总处理结果。')
    await input.press('Enter')
    const plan=page.locator('.msg-plan-card[data-status="pending"]')
    await plan.waitFor()
    const count=pane.locator('[data-block="tasks"] .insp-block-count')
    const title=pane.locator('[data-block="tasks"] .insp-block-head')
    assert.match(await title.innerText(),/0/)
    assert.equal(await page.locator('.msg-task-card').count(),0)
    await page.evaluate(installDeadlineSampler)
    const triggerEpoch=await clickEpochMs(plan.getByRole('button',{name:'确认执行'}))
    const deadlinePromise=page.evaluate(({triggerEpoch,id})=>window.simoDeadlineSample(
      triggerEpoch-performance.timeOrigin,5000,()=>({
        cards:[...document.querySelectorAll('.conversation-scroll .msg-task-card')]
          .map(card=>({id:card.getAttribute('data-task-id')?.trim() ?? '',messageId:card.closest('[data-timeline-message]')?.getAttribute('data-timeline-message') ?? ''})),
        activeSession:document.querySelector('.session-row.is-active[data-session-id]')?.getAttribute('data-session-id') ?? null,
        count:document.querySelector('aside.inspector[data-session="'+CSS.escape(id)+'"] [data-block="tasks"] .insp-block-head span')?.textContent?.trim() ?? '',
      }),state=>state.cards.length===1 && Boolean(state.cards[0].id) && Boolean(state.cards[0].messageId) && state.activeSession===id && state.count==='1'
    ),{triggerEpoch,id})
    const card=page.locator('.msg-task-card[data-task-id]')
    await Promise.all([
      card.waitFor({timeout:5000}),
      page.waitForFunction(()=>/1/.test(document.querySelector('.inspector [data-block="tasks"] .insp-block-head')?.innerText || ''),{}, {timeout:5000}),
      deadlinePromise,
    ])
    const deadline=await deadlinePromise
    assert.equal(await card.count(),1)
    task=await card.getAttribute('data-task-id')
    assert(task)
    assert.equal(deadline.state.cards[0].id,task,'the deadline-sampled message card must match the persistent inspector task row')
    const taskMessagesResponse=await page.request.get(new URL('/api/messages',page.url()).href,{params:{sessionId:id,limit:100},timeout:8000})
    assert.equal(taskMessagesResponse.status(),200)
    const taskMessages=(await taskMessagesResponse.json()).messages
    const persistedTaskMessage=taskMessages.find(message=>message.id===deadline.state.cards[0].messageId)
    assert(persistedTaskMessage,'the deadline-sampled card must resolve to a message returned for the active session')
    assert.equal(persistedTaskMessage.sessionId,id)
    assert.equal(persistedTaskMessage.taskId,task)
    assert(deadline.validAfterMs!==null && deadline.validAfterMs<=5000)
    const n=await count.count() ? await count.innerText() : await title.innerText()
    await snapshot('当前会话任务数从零到一')
    return {session:id,task,count:n,deadline}
  }})
  await check({id:'AC-CONV-009-08',title:'任务页签保持40像素收起、320像素展开和三个竖条入口',scope:'full',run:async()=>{
    assert(task)
    const tasks=nav.locator('button[data-tab="tasks"]')
    await page.evaluate(installDeadlineSampler)
    async function clickAndMeasure(button,width){
      const epoch=await clickEpochMs(button)
      return page.evaluate(({epoch,width})=>{
        const read=()=>{
          const pane=document.querySelector('aside.inspector'),nav=pane?.querySelector('.insp-rail'),body=pane?.querySelector('.insp-panel')
          return {width:pane?.getBoundingClientRect().width,rail:nav?.getBoundingClientRect().width,
            panel:body?.getBoundingClientRect().width,collapsed:pane?.dataset.collapsed,
            buttons:[...(nav?.querySelectorAll('button[data-tab]')||[])].map(button=>button.dataset.tab),
            selected:[...(nav?.querySelectorAll('button[aria-current=page]')||[])].map(button=>button.dataset.tab)}
        }
        return window.simoDeadlineSample(epoch-performance.timeOrigin,300,read,s=>
          Math.abs(s.width-width)<=1&&Math.abs(s.rail-40)<=1&&s.buttons.join(',')==='overview,tasks,deliverables'&&
          (width===40 ? s.collapsed==='true' : s.collapsed==='false'&&Math.abs(s.panel-280)<=1&&s.selected.join(',')==='tasks'))
      },{epoch,width})
    }
    const taskTab=await clickAndMeasure(tasks,320)
    const collapse=await clickAndMeasure(pane.getByRole('button',{name:'收起右栏'}),40)
    await snapshot('收起时的三个竖条图标')
    const expand=await clickAndMeasure(tasks,320)
    await snapshot('展开后的任务页签')
    const recollapse=await clickAndMeasure(tasks,40)
    return {closed:collapse.state.width,open:expand.state.width,closedAgain:recollapse.state.width,
      icons:collapse.state.buttons.length,samples:{taskTab,collapse,expand,recollapse}}
  }})
  await check({id:'AC-FILE-001-01',title:'从交付物展开后进入本会话文件页签',scope:'partial',run:async()=>{
    await nav.locator('button[data-tab="deliverables"]').click()
    const files=pane.getByRole('tab',{name:'文件',exact:true})
    await files.waitFor()
    await files.click()
    assert.equal(await files.getAttribute('aria-selected'),'true')
    await pane.getByRole('combobox',{name:'文件来源'}).waitFor()
    await snapshot('保留三图标时的文件页签')
    return {session:id,path:'交付物 → 文件'}
  }})
  await check({id:'AC-CONV-004-01',scope:'full',title:'按产品契约比对四对消息在1180和375像素下的位置与角色底色',run:async()=>{
    await page.locator('.session-row[data-session-id="main"] .session-title').click()
    await page.getByRole('button',{name:'新建会话',exact:true}).first().click()
    await sel.waitFor()
    const session=await sel.getAttribute('data-session-id')
    await page.locator('aside.inspector[data-session="'+session+'"]').waitFor()
    const local=page.locator('.conversation-scroll article.msg[data-session-id="'+session+'"]')
    for(const label of ['春','夏','秋','冬']) {
      const before=await local.and(page.locator('.from-agent')).count()
      await input.fill('请回复一个表示'+label+'天的字。')
      await input.press('Enter')
      const reply=local.and(page.locator('.from-agent')).nth(before)
      await reply.locator('.msg-text').filter({hasText:/./}).waitFor()
      await page.getByRole('button',{name:'停止',exact:true}).waitFor({state:'hidden',timeout:30000})
    }
    const observations=[]
    for (const width of [1180,375]) {
      await page.setViewportSize({width,height:1000})
      await local.first().scrollIntoViewIfNeeded()
      await snapshot('四对消息首屏-'+width)
      await local.last().scrollIntoViewIfNeeded()
      await snapshot('四对消息末屏-'+width)
      const values=await local.evaluateAll(rows=>rows.map(row=>{
        const role=row.classList.contains('from-user')?'user':'assistant'
        const roleLabel=row.querySelector('.msg-meta b')
        const bubble=row.querySelector('.msg-text')
        const style=getComputedStyle(row)
        const lineArea=row.closest('[data-timeline-message]').getBoundingClientRect()
        const card=row.getBoundingClientRect()
        const range=document.createRange()
        range.selectNodeContents(roleLabel)
        const label=range.getBoundingClientRect()
        const left=label.left-lineArea.left, right=lineArea.right-label.right
        const cardLeft=card.left-lineArea.left, cardRight=lineArea.right-card.right
        const alignment=Math.abs(cardLeft-cardRight)>1?(cardLeft<cardRight?'left':'right'):(left<right?'left':'right')
        const token=style.getPropertyValue('--msg-'+role).trim()
        const color=new OffscreenCanvas(1,1).getContext('2d')
        const normalized=value=>{color.fillStyle=value;return color.fillStyle}
        const matches=Boolean(token) && CSS.supports('color',token)
          && [row,row.querySelector('.msg-body'),bubble].some(el=>normalized(getComputedStyle(el).backgroundColor)===normalized(token))
        return {role,id:row.dataset.messageId,label:roleLabel.textContent,x:label.x,left,right,cardLeft,cardRight,
          alignment,token,matches,roleBackground:style.backgroundColor,
          textBackground:getComputedStyle(bubble).backgroundColor}
      }))
      assert.equal(values.filter(v=>v.role==='user').length,4)
      assert.equal(values.filter(v=>v.role==='assistant').length,4)
      observations.push({width,values})
    }
    const passed=observations.every(o=>o.values.every(v=>v.alignment===(v.role==='user'?'left':'right')
      && v.matches))
    if (!passed) {
      const err=new Error('四对消息的位置或底色与产品/组件契约未全部符合；两档实际坐标、底色与截图保存在本条记录。')
      err.observed=observations
      throw err
    }
    return observations
  }})
}
