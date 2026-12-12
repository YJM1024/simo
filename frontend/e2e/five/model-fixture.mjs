// Local scripted replies for the executable's normal model transport. No external model or credentials.
import http from 'node:http'
import {watchBrowserStops} from './stop-clock.mjs'

export async function startFixture(scenario,browserTarget) {
  const summary='已核对三个输入项目，结论已存入公开台账。'
  const call=(id,name,args)=>({tool_calls:[{index:0,id,type:'function',function:{name,arguments:JSON.stringify(args)}}]})
  const file=scenario==='p4-more'?'季度报告.md':'验收台账.md'
  const grant='我授权你在子会话独立跟进此预算差额。'
  const streams=new Map()
  const clock=()=>performance.timeOrigin+performance.now()
  const stops=[]
  let observedFollowup
  let followupReceipts=[]
  let childExecutions=0
  let p2TokenCalls=0
  let releaseP2Recovery
  const p2RecoveryGate=new Promise(resolve=>{releaseP2Recovery=resolve})
  let p2RecoveryReleased=false
  let p2TokenUsage=0
  const frame=(payload,finish=null)=>'data: '+JSON.stringify({id:'local-fixture',object:'chat.completion.chunk',
    model:'local-fixture',choices:[{index:0,delta:payload,finish_reason:finish}]})+'\n\n'
  const server=http.createServer(async(req,res)=>{
    if(scenario==='p2-token-budget' && req.method==='POST' && req.url==='/acceptance/release-token-recovery') {
      if(p2RecoveryReleased) { res.writeHead(409).end(); return }
      p2RecoveryReleased=true
      releaseP2Recovery()
      res.writeHead(204).end()
      return
    }
    if(scenario==='p1-progress' && req.method==='GET' && req.url==='/acceptance/followup-context') {
      res.writeHead(200,{'content-type':'application/json'}).end(JSON.stringify(observedFollowup??null))
      return
    }
    if(scenario==='p1-progress' && req.method==='GET' && req.url==='/acceptance/followup-replays') {
      res.writeHead(200,{'content-type':'application/json'}).end(JSON.stringify({followupReceipts,childExecutions}))
      return
    }
    if(scenario==='p1-stop' && req.method==='GET' && req.url==='/acceptance/stops') {
      res.writeHead(200,{'content-type':'application/json'}).end(JSON.stringify(stops))
      return
    }
    if(['p1-stop','p1-queues'].includes(scenario) && req.method==='GET' && req.url==='/acceptance/streams') {
      res.writeHead(200,{'content-type':'application/json'}).end(JSON.stringify(
        Object.fromEntries([...streams].map(([key,stream])=>[key,{openedAt:stream.openedAt,disconnectedAt:stream.disconnectedAt,released:stream.released}]))))
      return
    }
    if(scenario==='p1-stop' && req.method==='POST' && req.url==='/acceptance/release-survivor') {
      const stream=streams.get('SURVIVOR')
      if(!stream || stream.disconnectedAt || stream.released) {
        res.writeHead(409).end()
        return
      }
      stream.released=true
      stream.response.end(frame({content:'并行查看继续完成。'})+frame({},'stop')+'data: [DONE]\n\n')
      res.writeHead(204).end()
      return
    }
    const release=scenario==='p1-queues' && req.method==='POST' && /^\/acceptance\/release\/([a-z0-9-]+)$/.exec(req.url)
    if(release) {
      const stream=streams.get(release[1])
      if(!stream || stream.disconnectedAt || stream.released) {
        res.writeHead(409).end()
        return
      }
      stream.released=true
      stream.response.end(frame({content:'前置验收任务已完成。'})+frame({},'stop')+'data: [DONE]\n\n')
      res.writeHead(204).end()
      return
    }
    if (req.method!=='POST' || req.url!=='/v1/chat/completions') {
      res.writeHead(404).end()
      return
    }
    try {
      let raw=''
      for await(const chunk of req) {
        raw+=chunk
        if(raw.length>1024*1024) throw Error('oversize fixture request')
      }
      const {messages}=JSON.parse(raw)
      const system=messages[0]?.content || ''
      const lastTool=messages.filter(message=>message.role==='tool').at(-1)
      const held=['p1-stop','p1-wire'].includes(scenario) && /QA-STOP-(TARGET|SURVIVOR)/.exec(String(messages.at(-1)?.content??''))
      const prerequisite=scenario==='p1-queues' && system.includes('任务执行器') &&
        /QA-PREREQ-([a-z0-9-]+)/.exec(messages.find(message=>message.role==='user')?.content??'')
      let delta
      if(system.startsWith('判断用户消息')) delta={content:'{}'}
      else if(held || prerequisite || scenario==='p2-recovery' && system.includes('任务执行器')) {
        const id=held?.[1] || prerequisite?.[1] || 'RECOVERY-TASK-'+streams.size
        if(streams.has(id)) throw new Error('Duplicate held stream '+id)
        res.writeHead(200,{'content-type':'text/event-stream','cache-control':'no-cache'})
        const stream={response:res,openedAt:clock(),disconnectedAt:null,released:false}
        streams.set(id,stream)
        res.on('close',()=>{ if(!stream.released) stream.disconnectedAt=clock() })
        res.write(frame({role:'assistant'})+frame({content:'@@CATEGORY: consultation\n已开始本次流式查看。'}))
        return
      }
      else if(scenario==='p1-content' && messages.at(-1)?.role==='user' && messages.at(-1).content.includes('请发一张回执表单')) {
        delta=call('request_delivery_receipt','actions_invoke',{name:'chat.send_card',args:{
          fallbackText:'请填写回执上的签收人。',schema:{
            title:'签收回执',equivalence:{chatPrompt:'填写签收人并确认'},
            blocks:[{id:'receipt',type:'form',props:{fields:[{kind:'text',name:'recipient',label:'签收人'}]},
              actions:[{id:'confirm',action:'chat.send',label:'确认',route:'agent'}]}]
          }
        }})
      }
      else if(!system.includes('任务执行器')) delta={content:'已收到工作请求。'}
      else if(scenario==='p1-queues') delta={content:'已归并本次明确提供的验收输入。'}
      else if(scenario==='p2-token-budget' && system.includes('任务执行器')) {
        p2TokenCalls++
        if(p2TokenCalls===3 && !p2RecoveryReleased) {
          await Promise.race([p2RecoveryGate, new Promise(resolve=>res.once('close',resolve))])
          if(res.destroyed) return
        }
        p2TokenUsage=p2TokenCalls===1?6:p2TokenCalls===2?7:1
        delta=p2TokenCalls===1
          ?call('token-budget-read','read',{file_path:'main/acceptance/allowed.txt'})
          :{content:p2TokenCalls===2?'读取结果已收到；第二轮真实用量将超过本轮剩余预算。':'已在保留原读取回执的基础上完成剩余核对。'}
      }
      else if(scenario==='p1-task-boundaries' && system.includes('任务执行器')) {
        const priorTools=messages.filter(message=>message.role==='tool').length
        if(priorTools===0) delta=call('allowed-workspace-read','read',{file_path:'main/acceptance/allowed.txt'})
        else if(priorTools===1) delta=call('outside-workspace-read','read',{file_path:'../outside.txt'})
        else delta={content:'我已读取会话授权范围内的记录；越出工作区的读取被系统以403拒绝。'}
      }
      else if(scenario==='p4-invalid-generation' && system.includes('任务执行器')) {
        const filename=messages.map(message=>String(message.content??'')).join('\n').match(/(?:无效模板|合法文件)-[\w-]+\.pdf/)?.[0] || 'invalid-template.pdf'
        const valid=filename.startsWith('合法文件-')
        delta=lastTool
          ? {content:valid?'PDF 已生成并写入交付物。':'生成工具已返回参数错误；不再写入或重试产物。'}
          : call('p4-invalid-pdf','make_pdf',valid
            ? {filename,markdown:'# 合法生成验收\n\n正文已通过批准生成。'}
            : {filename})
      }
      else if(['p2-file','p4-more'].includes(scenario)) delta=lastTool?.content?.includes('OK:')
        ? {content:summary}
        : call('one_authorized_file','write',{file_path:file,content:'# '+file.slice(0,-3)+'\n三项记录已经核对。'})
      else if(system.includes('本次授权的输入为当前跟进任务')) {
        if(scenario==='p1-progress') {
          childExecutions++
          const prompt=messages.map(message=>String(message.content??'')).join('\n')
          observedFollowup={scopeInstruction:system.includes('额外的数据与操作需单独获得授权'),
            hasApprovedEvidence:prompt.includes('执行当前预算核对时发现一处差额，需要独立核验凭证。'),
            hasParentOnlyMarker:prompt.includes('QA-PARENT-PRIVATE-852'),
            agent:system.match(/本任务负责人：[^（]+（([^)）]+)）/)?.[1]??null}
        }
        delta={content:'凭证独立核查已完成。'}
      }
      else if(lastTool) {
        if(scenario==='p1-progress') followupReceipts=messages.filter(message=>message.role==='tool')
          .map(message=>({toolCallId:message.tool_call_id,content:message.content}))
        delta={content:'原任务继续并已核对其余记录。'}
      }
      else {
        const finding={issueKey:'预算差额',title:'预算差额核验',
          summary:'执行当前预算核对时发现一处差额，需要独立核验凭证。',grantQuote:grant}
        delta=call('one_progress_finding','follow_up',finding)
        if(scenario==='p1-progress') {
          const [repeat]=call('same_progress_finding','follow_up',finding).tool_calls
          delta.tool_calls.push({...repeat,index:1})
        }
      }
      res.writeHead(200,{'content-type':'text/event-stream','cache-control':'no-cache'})
      const usage=scenario==='p2-token-budget' && system.includes('任务执行器')
        ?'data: '+JSON.stringify({id:'local-fixture',object:'chat.completion.chunk',model:'local-fixture',choices:[],usage:{prompt_tokens:p2TokenUsage-1,completion_tokens:1,total_tokens:p2TokenUsage}})+'\n\n'
        :''
      res.end(frame({role:'assistant'})+frame(delta)+frame({},delta.tool_calls?'tool_calls':'stop')+usage+'data: [DONE]\n\n')
    } catch {
      if(!res.headersSent) res.writeHead(400)
      res.end()
    }
  })
  await new Promise((resolve,reject)=>server.once('error',reject).listen(0,'127.0.0.1',resolve))
  const browser=browserTarget?await watchBrowserStops(browserTarget,clock,entry=>stops.push(entry)):null
  return {url:'http://127.0.0.1:'+server.address().port+'/v1',
    browserURL:browser?.url,
    close:()=>Promise.all([browser?.close(),new Promise(resolve=>{
      server.close(resolve)
      server.closeAllConnections()
    })])}
}

export async function propose(page,request) {
  await page.getByRole('button',{name:'新建会话',exact:true}).first().click()
  const active=page.locator('.session-row.is-active:not([data-session-id="main"])')
  await active.waitFor()
  const id=await active.getAttribute('data-session-id')
  await page.locator('aside.inspector[data-session="'+id+'"]').waitFor()
  const box=page.getByRole('textbox',{name:'消息输入框'})
  await box.fill(request)
  await box.press('Enter')
  const plan=page.locator('.msg-plan-card[data-status="pending"][data-complexity="C2"]')
  await plan.waitFor()
  return {id,plan}
}
