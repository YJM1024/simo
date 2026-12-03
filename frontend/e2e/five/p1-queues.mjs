import assert from 'node:assert/strict'
import {setTimeout as wait} from 'node:timers/promises'

export async function run({page,baseURL,check,snapshot}) {
  let watchedTask
  const receivedEvents=[]
  page.on('websocket',socket=>socket.on('framereceived',({payload})=>{
    try{
      const message=JSON.parse(String(payload))
      const data=message.data??{}
      if(!watchedTask || (data.id!==watchedTask && data.taskId!==watchedTask) ||
          !['task.updated','task.step','task.progress'].includes(message.type)) return
      receivedEvents.push({at:Date.now(),type:message.type,id:message.id??null,status:data.status??null,
        steps:data.steps?.map(step=>step.status)??null,stepId:data.stepId??null,progress:data.progress??null,attempt:data.attempt??null})
    }catch{}
  }))
  const request=(method,url,data)=>page.request.fetch(baseURL+url,{method,...(data?{data}:{})})
  const body=async(method,url,status,data)=>{
    const response=await request(method,url,data)
    assert.equal(response.status(),status,method+' '+url+' '+await response.text())
    return response.json()
  }
  const tasks=id=>'/api/sessions/'+id+'/tasks'
  const detail=(id,task)=>body('GET',tasks(id)+'/'+task,200)
  const messages=id=>body('GET','/api/sessions/'+id+'/messages?scope=all',200)
  const pick=async(id,refresh=false)=>{
    if(refresh) await page.getByRole('button',{name:'刷新会话',exact:true}).click()
    await page.locator('.session-row[data-session-id="'+id+'"] .session-title').click()
    await page.locator('aside.inspector[data-session="'+id+'"]').waitFor()
  }
  const create=async title=>(await body('POST','/api/sessions',201,{title,parentId:'main',draft:false})).session.id
  async function poll(read,deadline,label) {
    do {
      const value=await read()
      if(value) return value
      await wait(45)
    } while(Date.now()<deadline)
    assert.fail(label)
  }
  await check({id:'AC-CONV-009-03',scope:'full',title:'先用真实服务积累20条已有消息，任务启动上下文只含用户显式目标、约束与本次输入',run:async()=>{
    const session=await create('历史隔离验收')
    const prefix='QA-HISTORY-RECENT-'
    for(let index=1;index<=10;index++){
      const issued=await body('POST','/api/chat',202,{sessionId:session,text:'你好，会话记录 '+prefix+index})
      assert(issued.messageId)
      await poll(async()=>{
        const {messages:history}=await messages(session)
        return history.filter(message=>message.role==='agent' && message.status==='done').length===index
      },Date.now()+20000,'普通对话未实际保存历史回执 '+index)
    }
    const history=(await messages(session)).messages
    assert.equal(history.length,20)
    assert.equal(history.filter(message=>message.role==='user' && message.text.includes(prefix)).length,10)
    await pick(session,true)
    const goal='整理本次提供的验收输入'
    const constraints=['只使用本次明确授权输入','产物仅保留在当前会话']
    const inputs=['本次独立检视数据项']
    const started=Date.now()
    const {tasks:created}=await body('POST',tasks(session),201,{mode:'plan',goal,inputs,constraints,
      tasks:[{key:'context',title:'任务启动上下文检查',mode:'plan'}]})
    assert.equal(created.length,1)
    const [task]=created
    const actual=await detail(session,task.id)
    const elapsed=Date.now()-started
    assert(elapsed<=1000,'任务启动上下文读取应在启动后 1s 内')
    assert.equal(actual.context.historyCount,0)
    assert.equal(actual.context.goal,goal)
    assert.deepEqual(actual.context.constraints,constraints)
    assert.deepEqual(actual.context.inputs,inputs)
    assert(!JSON.stringify(actual.context).includes(prefix))
    const inspector=page.locator('aside.inspector[data-session="'+session+'"]')
    await inspector.locator('button[data-tab="tasks"]:not([aria-disabled="true"])').click({timeout:20000})
    await inspector.locator('button.task-card[data-task-id="'+task.id+'"]').click()
    const view=page.getByRole('dialog',{name:'任务详情'}).locator('.task-context')
    await view.getByText(goal,{exact:true}).waitFor()
    assert.equal(await view.getByText('0 条',{exact:true}).count(),1)
    for(const constraint of constraints) assert.match(await view.innerText(),new RegExp(constraint))
    await view.scrollIntoViewIfNeeded()
    await snapshot('真实任务启动前已保存二十条历史，详情只显示当次目标及约束')
    await page.getByRole('button',{name:'关闭任务详情'}).click()
    return {session,taskId:task.id,history:history.length,elapsed,context:actual.context}
  }})
  await check({id:'AC-CONV-009-14',scope:'full',title:'独立释放真实前置执行流，记录 all、any、each 的任务开始时间和累计次数',run:async()=>{
    const model=new URL(process.env.SIMO_BASE_URL)
    const observations=[]
    for(const mode of ['all','any','each']){
      const session=await create('依赖启动语义 '+mode)
      await pick(session,true)
      const keys=[1,2,3].map(number=>mode+'-'+number)
      const {tasks:created}=await body('POST',tasks(session),201,{mode:'plan',tasks:[
        ...keys.map(key=>({key,title:'前置任务 QA-PREREQ-'+key})),
        {key:'join',title:'依赖合并 '+mode,dependsOn:keys,joinMode:mode},
      ]})
      assert.equal(created.length,4)
      const joined=created.at(-1)
      if(mode==='any'){
        watchedTask=joined.id
        await page.evaluate(id=>{
          const history=[]
          let previous=''
          const record=()=>{
            const card=document.querySelector('button.task-card[data-task-id="'+id+'"]')
            if(!card) return
            const value={status:card.getAttribute('data-status'),steps:card.querySelector('.task-card-steps')?.textContent??null,
              progress:card.querySelector('[data-task-progress]')?.getAttribute('data-task-progress')??null}
            const current=JSON.stringify(value)
            if(current!==previous){history.push({at:Date.now(),...value});previous=current}
          }
          record()
          new MutationObserver(record).observe(document.body,{subtree:true,childList:true,attributes:true,characterData:true})
          globalThis.__simoQACardTimeline=history
        },joined.id)
      }
      const loaded=async()=> (await detail(session,joined.id)).task
      await poll(async()=>{
        const response=await fetch(new URL('/acceptance/streams',model),{signal:AbortSignal.timeout(2000)})
        assert.equal(response.status,200)
        const streams=await response.json()
        return keys.every(key=>streams[key]?.openedAt && !streams[key].released)
      },Date.now()+18000,'三个实际前置执行流未各自等在调度点')
      const finished=[]
      const attempts=[]
      for(const [index,key] of keys.entries()){
        const release=await fetch(new URL('/acceptance/release/'+key,model),{method:'POST',signal:AbortSignal.timeout(2000)})
        assert.equal(release.status,204)
        const before=await poll(async()=>{
          const {task}=await detail(session,created[index].id)
          return task.status==='done' && task.finishedAt?task:false
        },Date.now()+18000,'释放的实际前置没有结束')
        finished.push(before.finishedAt)
        const mustRun=mode==='each' || mode==='all' && index===2 || mode==='any' && index===0
        if(mustRun){
          const expected=mode==='each'?index+1:1
          const complete=await poll(async()=>{
            const task=await loaded()
            return task.status==='done' && task.triggerCount===expected?task:false
          },Date.now()+18000,'依赖任务没有完成预期触发 '+mode+' '+expected)
          assert(complete.startedAt>=before.finishedAt)
          attempts.push({predecessorFinishedAt:before.finishedAt,startedAt:complete.startedAt,
            delay:complete.startedAt-before.finishedAt,attempt:complete.attempt,triggerCount:complete.triggerCount})
        } else if(mode==='all'){
          const task=await loaded()
          assert.equal(task.startedAt??0,0)
          assert.equal(task.waitingReason,'dependency')
        }
      }
      const terminal=await loaded()
      assert.equal(terminal.triggerCount,mode==='each'?3:1)
      assert.equal(terminal.attempt,mode==='each'?4:1)
      const button=page.getByRole('button',{name:'任务图',exact:true})
      await button.click()
      const graph=page.getByRole('dialog',{name:'任务图'})
      await graph.locator('.task-graph-node').filter({hasText:'依赖合并 '+mode}).waitFor()
      await snapshot('三个前置实际结束后的任务依赖图 '+mode)
      await graph.getByRole('button',{name:'关闭任务图'}).click()
      let cardProjection, cardTimeline, taskWire
      if(mode==='any'){
        const inspector=page.locator('aside.inspector[data-session="'+session+'"]')
        const tasksTab=inspector.locator('button[data-tab="tasks"]')
        if(await tasksTab.getAttribute('aria-current')!=='page') await tasksTab.click()
        const card=inspector.locator('button.task-card[data-task-id="'+joined.id+'"]')
        await card.waitFor()
        const sample=async(label)=>{
          const api=await detail(session,joined.id)
          return {label,ui:await card.innerText(),progress:await card.locator('[data-task-progress]').getAttribute('data-task-progress'),apiLegacy:api.task.steps.map(step=>step.status),apiNormalized:api.steps?.map(step=>step.status)??null}
        }
        cardProjection=[await sample('after terminal check')]
        await snapshot('独立读取任务终态后的首张任务卡')
        await page.waitForTimeout(500)
        cardProjection.push(await sample('after 500ms'))
        await page.waitForTimeout(1500)
        cardProjection.push(await sample('after 2000ms'))
        await snapshot('任务终态两秒后任务卡步骤计数')
        cardTimeline=await page.evaluate(()=>globalThis.__simoQACardTimeline)
        taskWire=receivedEvents.slice()
        watchedTask=undefined
        const firstTerminalFrame=taskWire.find(event=>event.type==='task.updated'&&event.status==='done')
        const stableTerminal=cardTimeline.find(value=>value.status==='done')
        assert(firstTerminalFrame&&stableTerminal,'require a true WebSocket terminal frame and observed terminal DOM')
        assert.deepEqual(firstTerminalFrame.steps,['done','done','done'])
        const contradictory=cardTimeline.filter(value=>value.status==='done' && value.steps!=='已完成 3/3 步')
        assert.deepEqual(contradictory,[],'task-card disagreed with completed steps after production WebSocket event')
        await page.reload({waitUntil:'domcontentloaded'})
        await pick(session,true)
        if(await tasksTab.getAttribute('aria-current')!=='page') await tasksTab.click()
        await card.waitFor()
        cardProjection.push(await sample('after original session reload'))
        await snapshot('原会话重开后的真实任务卡步骤计数')
      }
      observations.push({mode,session,joined:joined.id,finished,attempts,cardProjection,cardTimeline,taskWire})
    }
    const any=observations.find(item=>item.mode==='any').attempts[0]
    if(any.delay>500) {
      const error=new Error('首个前置结束到实际 any 任务 startedAt 为 '+any.delay+'ms，超过合同的 500ms。')
      error.observed=observations
      throw error
    }
    return observations
  }})
  await check({id:'AC-CONV-009-15',scope:'full',title:'接口取消前置任务后完整观察 30 秒，下游仍未开始且页面只有一张对应汇总卡',run:async()=>{
    const session=await create('取消后下游保持等待')
    await pick(session,true)
    const {batchId,tasks:created}=await body('POST',tasks(session),201,{mode:'plan',tasks:[
      {key:'before',title:'前置整理验收输入 QA-PREREQ-cancel-before'},
      {key:'after',title:'下游汇总本次结果',dependsOn:['before'],joinMode:'all'},
    ]})
    assert.equal(created.length,2)
    const [before,after]=created
    await poll(async()=>{
      const {task}=await detail(session,before.id)
      return task.status==='running' && task.startedAt
    },Date.now()+20000,'真实前置任务未启动')
    const canceled=await body('POST',tasks(session)+'/'+before.id+'/cancel?scope=chain',200,{})
    assert.equal(canceled.task.status,'cancelled')
    assert.equal(canceled.changed,true)
    assert(canceled.cancelled.includes(before.id))
    const start=Date.now()
    let samples=0
    do {
      const {task}=await detail(session,after.id)
      assert.equal(task.status,'pending')
      assert.equal(task.waitingReason,'dependency')
      assert.equal(task.startedAt??0,0)
      assert.equal(task.triggerCount??0,0)
      samples++
      await wait(Math.min(1000,Math.max(0,start+30000-Date.now())))
    } while(Date.now()<start+30000)
    const graph=await body('GET',tasks(session)+'/graph',200)
    const edge=graph.edges.find(item=>item.from===before.id && item.to===after.id)
    assert.equal(edge?.style,'dashed')
    const {messages:history}=await messages(session)
    const cardMessages=history.filter(item=>item.category==='task' && item.batchId===batchId)
    assert.equal(cardMessages.length,1)
    assert.equal(cardMessages[0].taskId,before.id)
    const cancellation=history.filter(item=>item.taskId===before.id && item.category==='progress' &&
      item.text.startsWith('任务结束') && item.text.includes('已取消'))
    assert.equal(cancellation.length,1)
    const summary=page.locator('.conversation-scroll .msg-task-summary[data-batch-id="'+batchId+'"]')
    await summary.waitFor()
    assert.equal(await summary.count(),1)
    await summary.locator('[data-task-id="'+after.id+'"]').getByText('下游汇总本次结果').waitFor()
    await page.locator('article.msg[data-message-id="'+cancellation[0].id+'"]').filter({hasText:'已取消'}).waitFor()
    const inspector=page.locator('aside.inspector[data-session="'+session+'"]')
    const tasksTab=inspector.locator('button[data-tab="tasks"]')
    if(await tasksTab.getAttribute('aria-current')!=='page') await tasksTab.click()
    await inspector.locator('button.task-card[data-task-id="'+after.id+'"]').getByText('未开始',{exact:true}).waitFor()
    await inspector.locator('button.task-card[data-task-id="'+before.id+'"]').getByText('已取消',{exact:true}).waitFor()
    await summary.scrollIntoViewIfNeeded()
    await snapshot('取消前置后仍只有一张任务卡，下游持续显示未开始')
    return {session,taskIds:[before.id,after.id],batchId,elapsedMs:Date.now()-start,samples,
      downstreamStarts:0,summaryId:cardMessages[0].id,cancellationId:cancellation[0].id,edge:edge.style}
  }})
}
