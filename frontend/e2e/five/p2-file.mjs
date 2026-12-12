import assert from 'node:assert/strict'
import {createHash} from 'node:crypto'
import {readFile} from 'node:fs/promises'
import path from 'node:path'
import {setTimeout as wait} from 'node:timers/promises'
import {propose} from './model-fixture.mjs'
import {installDeadlineSampler} from './deadline-sample.mjs'

export async function run({page,context,baseURL,check,snapshot,out}) {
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
  await check({id:'AC-CONV-009-16',scope:'full',title:'真实任务交付组显示文件类型与来源任务，Chrome 下载原件字节数吻合',run:async()=>{
    assert(standalone)
    const {session,task,filename}=standalone
    const response=await page.request.get(baseURL+'/api/sessions/'+session+'/deliverables')
    assert.equal(response.status(),200)
    const {groups}=await response.json()
    const group=groups.find(item=>item.taskId===task.id)
    assert(group)
    assert.equal(group.taskTitle,task.title)
    assert.equal(group.files.length,1)
    const [file]=group.files
    assert.equal(file.name,filename)
    assert.equal(file.typeBadge,'doc')
    await page.getByRole('tab',{name:'任务交付物',exact:true}).click()
    const visible=page.locator('.deliverable-group[data-task-id="'+task.id+'"]')
    await visible.waitFor()
    assert.equal(await visible.locator('.deliverable-group-title').innerText(),task.title)
    const document=visible.locator('.deliverable-file').filter({hasText:filename})
    assert.equal(await document.locator('.deliverable-badge[data-type="doc"]').count(),1)
    await snapshot('同一真实任务的交付物类型与来源')
    const preview=context.waitForEvent('page')
    await document.getByRole('button',{name:'下载 '+filename,exact:true}).click()
    const opened=await preview
    try {
      await opened.waitForLoadState('domcontentloaded')
      assert.equal(new URL(opened.url()).pathname,new URL(file.previewUrl||file.downloadUrl,baseURL).pathname)
    } finally { await opened.close() }
    await page.getByRole('tab',{name:'文件',exact:true}).click()
    const entry=page.locator('aside.inspector .file-row').filter({hasText:filename})
    const native=page.waitForEvent('download')
    await entry.getByRole('link',{name:'下载 '+filename,exact:true}).click()
    const download=await native
    const bytes=await readFile(await download.path())
    assert.equal(download.suggestedFilename(),filename)
    assert.equal(bytes.length,file.size)
    const durablePath=path.join(out,'P1-009-16-'+filename)
    await download.saveAs(durablePath)
    const downloadCompletedAt=await page.evaluate(()=>performance.timeOrigin+performance.now())
    await page.evaluate(installDeadlineSampler)
    const deliverablesEndpoint='/api/sessions/'+encodeURIComponent(session)+'/deliverables'
    const deadlineSample=await page.evaluate(({triggerEpochMs,filename,endpoint})=>{
      window.__p1DeliverablesAtDeadline=null
      return window.simoDeadlineSample(
        triggerEpochMs-performance.timeOrigin,
        5000,
        ()=>{
          const nowEpoch=performance.timeOrigin+performance.now()
          if(nowEpoch>=triggerEpochMs+5000&&!window.__p1DeliverablesAtDeadline){
            window.__p1DeliverablesRequestStartedAt=nowEpoch
            window.__p1DeliverablesAtDeadline=fetch(endpoint,{cache:'no-store'}).then(async response=>({status:response.status,body:await response.json()}))
          }
          return {visible:[...document.querySelectorAll('aside.inspector .file-row')].some(node=>node.textContent?.includes(filename)),requestStartedAt:window.__p1DeliverablesRequestStartedAt??null}
        },
        state=>state.visible
      )
    },{triggerEpochMs:downloadCompletedAt,filename,endpoint:deliverablesEndpoint})
    const sampledAt=deadlineSample.sampledEpochMs
    assert.equal(deadlineSample.state.visible,true)
    assert(deadlineSample.state.requestStartedAt>=downloadCompletedAt+5000)
    const laterWire=await page.evaluate(()=>window.__p1DeliverablesAtDeadline)
    assert.equal(laterWire.status,200)
    const laterGroups=laterWire.body.groups
    const laterGroup=laterGroups.find(item=>item.taskId===task.id)
    assert(laterGroup)
    assert.equal(laterGroup.files.length,1)
    assert.equal(laterGroup.files[0].id,file.id)
    assert.equal(laterGroup.files[0].size,file.size)
    const laterEntry=page.locator('aside.inspector .file-row').filter({hasText:filename})
    await laterEntry.waitFor()
    const laterBytes=await readFile(durablePath)
    assert.equal(laterBytes.length,file.size)
    assert.deepEqual(laterBytes,bytes,'the downloaded file contents must remain unchanged at the five-second sample')
    await snapshot('实际下载同一任务生成的原件')
    return {session,taskId:task.id,taskTitle:task.title,typeBadge:file.typeBadge,file:filename,bytes:bytes.length,
      sha256:createHash('sha256').update(bytes).digest('hex'),downloadCompletedAt,sampledAt,sampleOffsetMs:deadlineSample.lagMs,
      requestStartedAt:deadlineSample.state.requestStartedAt,fileId:file.id}
  }})
  await check({id:'AC-CONV-009-17',scope:'full',title:'从只有一项真实任务的会话切向空会话，侧栏和服务查询均不显示其他会话任务',run:async()=>{
    assert(standalone)
    const {session,task}=standalone
    await page.getByRole('button',{name:'任务图',exact:true}).click()
    const graph=page.getByRole('dialog',{name:'任务图'})
    await graph.locator('.task-graph-node').filter({hasText:task.title}).waitFor()
    assert.equal(await graph.locator('.task-graph-node').count(),1)
    await graph.getByRole('button',{name:'关闭任务图'}).click()
    const created=await page.request.post(baseURL+'/api/sessions',{data:{title:'验收无此任务的隔离会话',parentId:'main',draft:false}})
    assert.equal(created.status(),201)
    const other=(await created.json()).session.id
    await page.getByRole('button',{name:'刷新会话',exact:true}).click()
    const started=Date.now()
    await page.locator('.session-row[data-session-id="'+other+'"] .session-title').click()
    const inspector=page.locator('aside.inspector[data-session="'+other+'"]')
    await inspector.locator('.insp-foot').filter({hasText:/任务 0/}).waitFor({timeout:1000})
    assert(Date.now()-started<=1000)
    assert.equal(await page.getByRole('button',{name:'任务图',exact:true}).count(),0)
    assert.equal(await page.locator('.task-graph-node').count(),0)
    const [list,diagram,detail]=await Promise.all([
      page.request.get(baseURL+'/api/sessions/'+other+'/tasks'),
      page.request.get(baseURL+'/api/sessions/'+other+'/tasks/graph'),
      page.request.get(baseURL+'/api/sessions/'+other+'/tasks/'+task.id),
    ])
    assert.equal(list.status(),200)
    assert.equal(diagram.status(),200)
    assert.equal(detail.status(),404)
    assert.deepEqual((await list.json()).tasks,[])
    assert.deepEqual((await diagram.json()).nodes,[])
    await snapshot('隔离会话没有任务、任务图与外来结果')
    await page.locator('.session-row[data-session-id="'+session+'"] .session-title').click()
    await page.locator('aside.inspector[data-session="'+session+'"]').waitFor()
    return {owner:session,other,onlyTask:task.id,otherTasks:0,otherNodes:0,detailStatus:detail.status()}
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
    const files=await page.request.get(baseURL+'/api/sessions/'+session+'/files')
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
