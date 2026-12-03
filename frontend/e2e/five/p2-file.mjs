import assert from 'node:assert/strict'
import {createHash} from 'node:crypto'
import {readFile} from 'node:fs/promises'
import path from 'node:path'
import {setTimeout as wait} from 'node:timers/promises'
import {propose} from './model-fixture.mjs'

export async function run({page,baseURL,check,snapshot,out}) {
  let standalone
  await check({id:'AC-TASK-003-03',scope:'full',title:'任务真实交付文件，结束后 30 秒内开始、结束回执原样且未重复',run:async()=>{
    const {id,plan}=await propose(page,'请按三步完成验收台账：1. 汇总输入 2. 核对三项记录 3. 写文件 验收台账.md，供我核对下载。')
    await plan.getByRole('button',{name:'确认执行'}).click()
    const card=page.locator('.msg-task-card').filter({has:page.getByRole('button',{name:'确认',exact:true})})
    await card.waitFor({timeout:25000})
    const task=await card.getAttribute('data-task-id')
    await snapshot('独立写入操作等待单次审批')
    await card.getByRole('button',{name:'确认',exact:true}).click()
    const messages=page.locator('.conversation-scroll .msg[data-session-id="'+id+'"][data-task-id="'+task+'"]')
    const end=messages.filter({hasText:'任务结束'}).filter({hasText:'验收台账.md'})
    await end.waitFor({timeout:25000})
    assert.equal(await end.count(),1)
    assert.match(await end.innerText(),/结论/)
    assert.match(await end.innerText(),/产物[：:]\s*验收台账\.md/)
    const start=messages.filter({hasText:'任务开始'})
    assert.equal(await start.count(),1)
    const detailResponse=await page.request.get(baseURL+'/api/sessions/'+id+'/tasks/'+task)
    assert.equal(detailResponse.status(),200)
    const taskDetail=await detailResponse.json()
    assert.equal(taskDetail.task.status,'done')
    assert.equal(taskDetail.task.reportMessageId,await start.getAttribute('data-message-id'))
    assert.equal(taskDetail.task.endMessageId,await end.getAttribute('data-message-id'))
    const receiptIds=async()=>{
      const result=await page.request.get(baseURL+'/api/sessions/'+id+'/messages?scope=all')
      assert.equal(result.status(),200)
      return (await result.json()).messages.filter(item=>item.taskId===task).map(item=>item.id)
    }
    const initialReceiptIds=await receiptIds()
    const sampledAt=Date.now()
    standalone={session:id,task:taskDetail.task,filename:'验收台账.md'}
    const before=await messages.evaluateAll(rows=>rows.map(row=>row.dataset.messageId))
    await snapshot('成功结束的回执列出公开文件名')
    await page.locator('.insp-rail button[data-tab="tasks"]').click()
    await page.locator('button.task-card[data-task-id="'+task+'"]').click()
    const detail=page.getByRole('dialog',{name:'任务详情'})
    const entry=detail.locator('.task-file').filter({hasText:'验收台账.md'})
    await entry.waitFor()
    assert.equal(await detail.locator('.task-file').count(),1)
    await snapshot('任务详情显示同一公开文件')
    await detail.getByRole('button',{name:'关闭任务详情'}).click()
    await page.locator('.insp-rail button[data-tab="deliverables"]').click()
    const files=page.getByRole('tab',{name:'文件',exact:true})
    await files.click()
    const row=page.locator('aside.inspector .file-row').filter({hasText:'验收台账.md'})
    await row.waitFor()
    const df=page.waitForEvent('download')
    await row.getByRole('link',{name:/下载/}).click()
    const dl=await df
    assert.equal(dl.suggestedFilename(),'验收台账.md')
    const durablePath=path.join(out,dl.suggestedFilename())
    await dl.saveAs(durablePath)
    const bytes=await readFile(durablePath)
    assert.match(bytes.toString('utf8'),/三项记录已经核对/)
    await page.getByRole('button',{name:'刷新会话'}).click()
    await end.waitFor()
    await wait(Math.max(0,sampledAt+30000-Date.now()))
    const laterReceiptIds=await receiptIds()
    assert.deepEqual(laterReceiptIds,initialReceiptIds)
    assert.deepEqual(await messages.evaluateAll(rows=>rows.map(item=>item.dataset.messageId)),before)
    await snapshot('同名台账可下载且终态 30 秒后回执没有重复')
    return {session:id,task,filename:dl.suggestedFilename(),sha256:createHash('sha256').update(bytes).digest('hex'),
      sampledAt,sampledAgainAt:Date.now(),initialReceiptIds,laterReceiptIds}
  }})
  await check({id:'AC-TASK-003-05',scope:'full',title:'同会话的单任务与工作流任务各真实交付文件，比较两类结束消息的字段',run:async()=>{
    assert(standalone,'单任务必须已完成实际文件交付')
    const {session}=standalone
    const composer=page.getByRole('textbox',{name:'消息输入框'})
    await composer.fill('请启动验收工作流，整理同一主题资料。mock:workflow-2')
    await page.getByRole('button',{name:'发送',exact:true}).click()
    await page.locator('.conversation-scroll .from-agent').filter({hasText:'已拆解为 2 个任务'}).first().waitFor({timeout:20000})
    const list=await page.request.get(baseURL+'/api/workflows?sessionId='+session)
    assert.equal(list.status(),200)
    const workflows=(await list.json()).workflows
    assert.equal(workflows.length,1)
    const workflow=workflows[0]
    const detail=await page.request.get(baseURL+'/api/workflows/'+workflow.id)
    assert.equal(detail.status(),200)
    const flow=(await detail.json()).workflow
    assert.equal(flow.tasks.length,2)
    const taskId=flow.tasks[0].id
    let approval
    const deadline=Date.now()+20000
    while(!approval && Date.now()<deadline){
      const response=await page.request.get(baseURL+'/api/approvals?sessionId='+session)
      assert.equal(response.status(),200)
      const {approvals=[]}=await response.json()
      approval=approvals.find(item=>item.status==='pending' && item.tool==='write' &&
        JSON.stringify(item.args).includes(standalone.filename))
      if(!approval) await wait(100)
    }
    assert(approval,'工作流的真实写入审批必须出现在所属会话审批队列')
    const approvalPath='/api/approvals/'+approval.id
    const denied=await page.request.post(baseURL+approvalPath+'?sessionId=main',{data:{decision:'allow_once'}})
    assert.equal(denied.status(),404)
    await page.getByRole('button',{name:'工具与能力',exact:true}).click()
    await page.getByRole('textbox',{name:'作用会话'}).fill(session)
    const pending=page.locator('.approval-card').filter({hasText:standalone.filename})
    await pending.scrollIntoViewIfNeeded()
    await snapshot('从工作流所有会话读取真实待审批写入')
    const resolved=page.waitForResponse(response=>response.request().method()==='POST' &&
      new URL(response.url()).pathname===approvalPath)
    await pending.getByRole('button',{name:'仅本次允许',exact:true}).click()
    const def=await resolved
    assert.equal(def.status(),200)
    assert.equal((await def.json()).approval.status,'approved')
    await page.getByRole('button',{name:'对话',exact:true}).click()
    await page.locator('.session-row.is-active[data-session-id="'+session+'"]').waitFor()
    const visible=page.locator('.conversation-scroll article.msg[data-task-id="'+taskId+'"]')
      .filter({hasText:'任务结束'}).filter({hasText:/产物[：:]\s*验收台账-2\.md/})
    await visible.waitFor({timeout:30000})
    const response=await page.request.get(baseURL+'/api/sessions/'+session+'/tasks/'+taskId)
    assert.equal(response.status(),200)
    const {task}=await response.json()
    assert.equal(task.status,'done')
    assert(!task.waitingReason)
    assert.equal(task.attempt,1)
    assert.equal(task.workflowId,workflow.id)
    assert.equal(task.endMessageId,await visible.getAttribute('data-message-id'))
    let next
    const nextDeadline=Date.now()+20000
    do {
      const response=await page.request.get(baseURL+'/api/sessions/'+session+'/tasks/'+flow.tasks[1].id)
      assert.equal(response.status(),200)
      next=(await response.json()).task
      if(!next.reportMessageId) await wait(60)
    } while(!next.reportMessageId && Date.now()<nextDeadline)
    assert(next.reportMessageId,'审批后工作流须真实启动下一任务')
    const replay=await page.request.post(baseURL+approvalPath+'?sessionId='+session,{data:{decision:'allow_once'}})
    assert.equal(replay.status(),409)
    const history=await page.request.get(baseURL+'/api/sessions/'+session+'/messages?scope=all')
    assert.equal(history.status(),200)
    const {messages}=await history.json()
    const filenames=[standalone.filename,'验收台账-2.md']
    const done=[standalone.task,task].map((item,index)=>{
      const receipts=messages.filter(message=>message.taskId===item.id && message.text.startsWith('任务结束'))
      assert.equal(receipts.length,1)
      const receipt=receipts[0]
      assert.equal(receipt.id,item.endMessageId)
      assert.equal(receipt.category,'progress')
      assert(receipt.text.includes(filenames[index]))
      return receipt
    })
    assert.equal(done[0].workflowId,undefined)
    assert.equal(done[1].workflowId,workflow.id)
    const keys=item=>Object.keys(item).filter(key=>key!=='workflowId').sort()
    assert.deepEqual(keys(done[0]),keys(done[1]))
    const files=await page.request.get(baseURL+'/api/sessions/'+session+'/files?kind=workspace')
    assert.equal(files.status(),200)
    const {files:items}=await files.json()
    for(const name of filenames){
      const matches=items.filter(entry=>entry.name===name)
      assert.equal(matches.length,1)
      const [item]=matches
      assert(item?.downloadUrl,'实际文件清单应含 '+name)
      const file=await page.request.get(new URL(item.downloadUrl,baseURL).href)
      assert.equal(file.status(),200)
      assert.match(await file.text(),/三项记录已经核对/)
    }
    await snapshot('工作流也在本会话列出与单任务同构的终态回执与产物')
    return {session,workflowId:workflow.id,taskIds:[standalone.task.id,taskId],endMessageIds:done.map(item=>item.id),
      commonFields:keys(done[0]),filenames,approvalId:approval.id,otherSessionStatus:denied.status(),
      replayStatus:replay.status(),nextTask:{id:next.id,status:next.status,reportMessageId:next.reportMessageId}}
  }})
}
