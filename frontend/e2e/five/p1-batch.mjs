import assert from 'node:assert/strict'

// The batch creation API is a real production input. The browser receives the resulting events and reads the public UI.
export async function run({page,baseURL,check,snapshot}) {
  await check({id:'AC-CONV-009-02',scope:'full',method:'正式批量创建接口与真实网页',
    title:'分别一次提交10项和12项，消息流只生成一张汇总卡，两次展开与收起均显示精确的标题、数量和任务集合',
    run:async()=>{
      const observed=[]
      const sessionRows=page.locator('.session-row')
      for(const size of [10,12]) {
        await page.locator('.session-row[data-session-id="main"] .session-title').click()
        const prior=await sessionRows.evaluateAll(nodes=>nodes.map(n=>n.dataset.sessionId))
        await page.getByRole('button',{name:'新建会话',exact:true}).first().click()
        await page.waitForFunction(ids=>{
          const id=document.querySelector('.session-row.is-active')?.dataset.sessionId
          return id && !ids.includes(id) && document.querySelector('aside.inspector')?.dataset.session===id
        },prior)
        const session=await page.locator('.session-row.is-active').getAttribute('data-session-id')
        const box=page.getByRole('textbox',{name:'消息输入框'})
        await box.fill('请回复收到第'+size+'份清单。')
        await page.getByRole('button',{name:'发送',exact:true}).click()
        await page.locator('.conversation-scroll .from-agent[data-session-id="'+session+'"] .msg-text').filter({hasText:/./}).first().waitFor()
        const tasks=Array.from({length:size},(_,i)=>({key:'k'+(i+1),title:'核对第'+(i+1)+'项登记',mode:'plan',goal:'核对登记'}))
        const res=await page.request.post(baseURL+'/api/sessions/'+session+'/tasks',{
          data:{mode:'plan',goal:'登记清单',constraints:['各项独立'],inputs:['本次登记册'],tasks,clientMutationId:'batch-e2e-'+size}})
        assert.equal(res.status(),201)
        const data=await res.json()
        assert.equal(data.tasks.length,size)
        const card=page.locator('.conversation-scroll .msg-task-summary[data-batch-id="'+data.batchId+'"]')
        const rows=card.locator('.msg-task-summary-item')
        await card.getByText('已创建 '+size+' 个任务',{exact:true}).waitFor()
        await rows.nth(9).waitFor()
        assert.equal(await rows.count(),10)
        assert.equal(await page.locator('.conversation-scroll .msg-task-summary').count(),1)
        const titleSet=tasks.map(t=>t.title).sort()
        const more=card.getByRole('button',{name:'还有 2 条',exact:true})
        if(size===12) {
          await more.waitFor()
          await snapshot('十二项默认只显十行')
          await more.click()
        } else await card.getByRole('button',{name:'展开',exact:true}).click()
        await rows.nth(size-1).waitFor()
        await page.waitForTimeout(500)
        assert.equal(await rows.count(),size)
        assert.deepEqual((await rows.locator('.msg-task-summary-title').allInnerTexts()).sort(),titleSet)
        assert.deepEqual((await rows.evaluateAll(nodes=>nodes.map(n=>n.dataset.taskId))).sort(), data.tasks.map(t=>t.id).sort())
        assert.equal(await more.count(),0)
        await snapshot('展开后的'+size+'项完整任务集合')
        await card.getByRole('button',{name:'收起',exact:true}).click()
        await page.waitForFunction(id=>document.querySelectorAll('.msg-task-summary[data-batch-id="'+id+'"] .msg-task-summary-item').length===10,data.batchId)
        if(size===12) await more.waitFor()
        observed.push({session,batch:data.batchId,size,initial:10,expanded:size,collapsed:10})
      }
      return observed
    }})
}
