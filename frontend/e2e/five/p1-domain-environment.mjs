import assert from 'node:assert/strict'
import {DatabaseSync} from 'node:sqlite'
import {basename,join} from 'node:path'
import {restartIsolatedProduct} from './restart-isolated.mjs'
import {verifyDeniedOrigin} from './denied-origin.mjs'

export async function run({page,context,baseURL,check,snapshot}) {
  const editor=page.getByRole('textbox',{name:'消息输入框'})
  const send=page.getByRole('button',{name:'发送',exact:true})
  const messages=page.locator('.conversation-scroll article.msg[data-message-id]')
  const row=id=>page.locator('.session-row[data-session-id="'+id+'"]')
  const read=async id=>{
    const response=await page.request.get(baseURL+'/api/sessions/'+id+'/messages?scope=all')
    assert.equal(response.status(),200)
    return (await response.json()).messages
  }
  const submit=async(text,id)=>{
    await editor.fill(text)
    const response=page.waitForResponse(res=>new URL(res.url()).pathname==='/api/chat' && res.request().method()==='POST' && res.request().postDataJSON()?.sessionId===id)
    await send.click()
    assert.equal((await response).status(),202)
    await messages.filter({hasText:text}).first().waitFor()
    await page.getByRole('button',{name:'停止',exact:true}).waitFor({state:'hidden'})
  }
  const activate=async id=>{
    await row(id).locator('.session-title').click()
    await row(id).and(page.locator('.is-active')).waitFor()
  }
  const create=async(parentId,title)=>{
    const response=await page.request.post(baseURL+'/api/sessions',{data:{parentId,title,draft:false}})
    assert.equal(response.status(),201)
    return (await response.json()).session.id
  }
  async function layout(){
    return editor.evaluate(node=>{
      const box=node.getBoundingClientRect(),pane=document.querySelector('aside.inspector')
      const centre=document.elementFromPoint(box.x+box.width/2,box.y+box.height/2)
      const css=getComputedStyle(node),button=document.querySelector('button[aria-label="发送"]') ?? [...document.querySelectorAll('button')].find(b=>b.textContent.trim()==='发送')
      return {width:innerWidth,scrollWidth:document.documentElement.scrollWidth,editor:{x:box.x,y:box.y,width:box.width,height:box.height,visibleAtCentre:centre===node||node.contains(centre),font:css.fontSize,color:css.color,padding:css.padding},sendVisible:!!button?.getClientRects().length,rightVisible:pane.getBoundingClientRect().width>0}
    })
  }
  await check({id:'TC-P1-M02',scope:'partial',title:'三档尺寸逐一核对首屏、长消息、右栏及输入框并保留十二张截图供视觉核对',run:async()=>{
    const result=[]
    for(const width of [375,768,1280]){
      const fresh=await context.newPage()
      try{
        await fresh.setViewportSize({width,height:840})
        await fresh.goto(baseURL)
        await fresh.getByRole('textbox',{name:'消息输入框'}).waitFor()
        assert.equal(await fresh.evaluate(()=>document.documentElement.scrollWidth),width)
        await snapshot(width+' 首屏布局',fresh)
      }finally{await fresh.close()}
    }
    const text='请记录三档屏幕文字换行核对。'+('青山映在水里，岸上的人把经过写成一段文字。'.repeat(22))
    await submit(text,'main')
    for(const width of [375,768,1280]){
      await page.setViewportSize({width,height:840})
      await messages.filter({hasText:text}).first().scrollIntoViewIfNeeded()
      const body=await layout()
      assert.equal(body.scrollWidth,width)
      assert(body.editor.width>32 && body.editor.visibleAtCentre && body.sendVisible)
      await snapshot(width+' 长消息换行与输入区域')
      const right=page.getByRole('complementary',{name:'会话右栏',includeHidden:true})
      if(width===375) assert.equal(await right.isVisible(),false)
      else {
        const open=right.locator('button[data-tab="deliverables"]')
        if(await open.getAttribute('aria-current')!=='page'||await open.getAttribute('aria-expanded')!=='true') await open.click()
        await right.getByRole('tab',{name:'文件',exact:true}).waitFor()
      }
      await snapshot(width+' 右栏与输入区域的位置')
      if(width===768) await right.locator('.insp-drawer-close').click()
      await editor.fill('这里是一段在输入框内的草稿')
      await editor.focus()
      const geometry=await layout()
      assert.equal(geometry.width,width)
      assert.equal(geometry.scrollWidth,width)
      assert(geometry.editor.visibleAtCentre && geometry.sendVisible)
      await snapshot(width+' 输入控件与可见草稿')
      await editor.fill('')
      result.push({width,body,geometry})
    }
    return {viewports:result,visualReference:'docs/visual-language.md，三档首屏/正文/右栏/输入共12张，像素审阅独立记录'}
  }})

  if(new URL(baseURL).port==='8787') await check({id:'TC-P1-M01',scope:'full',title:'独立部署在8787，浏览器新建、发送、读取设置，原进程重启后验证同一消息及设置',run:async()=>{
    assert(process.send && basename(process.env.SIMO_HOME||'').startsWith('simo-five-p1-domain-environment-'))
    const errors=[]
    const observe=error=>errors.push(String(error))
    page.on('pageerror',observe)
    try{
      await page.reload()
      await editor.waitFor()
      await page.getByRole('button',{name:'新建会话',exact:true}).first().click()
      const selected=page.locator('.session-row.is-active:not([data-session-id="main"])')
      await selected.waitFor()
      const id=await selected.getAttribute('data-session-id')
      const text='在独立8787部署中持久化这个会话记录。'
      await submit(text,id)
      const before=(await read(id)).filter(m=>m.role==='user' && m.text===text)
      assert.equal(before.length,1)
      const settings=async()=>{
        const response=await page.request.get(baseURL+'/api/settings/model')
        assert.equal(response.status(),200)
        const json=await response.json()
        assert(Object.keys(json).length>0)
        return json
      }
      const expected=await settings()
      await snapshot('8787独立部署的会话及原始消息')
      const restart=await restartIsolatedProduct()
      assert.notEqual(restart.oldPid,restart.newPid)
      await page.reload()
      await activate(id)
      await messages.filter({hasText:text}).first().waitFor()
      assert.deepEqual((await read(id)).filter(m=>m.id===before[0].id),before)
      assert.deepEqual(await settings(),expected)
      assert.deepEqual(errors,[])
      await snapshot('8787同一部署重启后会话消息持久')
      await activate('main')
      return {port:8787,sessionId:id,messageId:before[0].id,oldPID:restart.oldPid,newPID:restart.newPid,settingsPersisted:true,fatalErrors:errors}
    }finally{page.off('pageerror',observe)}
  }})

  await check({id:'TC-P1-M04',scope:'full',title:'离线发送保留草稿，联网手工重试只发一次，真实进程重启后自动重连',run:async()=>{
    const text='断线之前写下而在恢复后发出的独立消息。'
    const before=await read('main')
    await context.setOffline(true)
    try{
      await editor.fill(text)
      const [request]=await Promise.all([page.waitForEvent('requestfailed',{predicate:req=>new URL(req.url()).pathname==='/api/chat'}),send.click()])
      assert(request.failure()?.errorText)
      await page.getByRole('alert').first().waitFor()
      assert.equal(await editor.inputValue(),text)
      await snapshot('浏览器实际断网导致发送失败且草稿仍可重试')
    }finally{await context.setOffline(false)}
    assert.equal((await read('main')).filter(m=>m.text===text).length,0)
    await submit(text,'main')
    const stored=(await read('main')).filter(m=>m.text===text)
    assert.equal(stored.length,1)
    const restart=await restartIsolatedProduct()
    assert.notEqual(restart.oldPid,restart.newPid)
    await page.getByText('已连接',{exact:true}).first().waitFor()
    const peer='重启后由另一客户端发出的连通性校验。'
    const result=await page.request.post(baseURL+'/api/chat',{data:{sessionId:'main',text:peer}})
    assert.equal(result.status(),202)
    await messages.filter({hasText:peer}).first().waitFor()
    assert.equal(await messages.and(page.locator('.from-user')).locator('.msg-text').filter({hasText:text}).count(),1)
    const readBack=await read('main')
    assert.equal(readBack.filter(m=>m.text===peer && m.role==='user').length,1)
    assert.equal(readBack.filter(m=>m.id===stored[0].id).length,1)
    await snapshot('重启后原消息保留且新消息唯一到达')
    return {initialCount:before.length,originalId:stored[0].id,oldPID:restart.oldPid,newPID:restart.newPid,peerText:peer}
  }})

  await check({id:'TC-P1-M08',scope:'full',title:'切换到真实第二标签阅读后台会话，清除的未读在刷新与服务重启后持续',run:async()=>{
    const child=await create('main','标签焦点与已读位置')
    await page.getByRole('button',{name:'刷新会话',exact:true}).click()
    await row(child).waitFor()
    const peer=await context.newPage()
    try{
      await peer.goto(baseURL)
      await peer.locator('.session-row.is-active[data-session-id="main"]').waitFor()
      const seen=(tab,id)=>tab.locator('.session-row[data-session-id="'+id+'"]').getByLabel('未读')
      await page.bringToFront()
      await editor.focus()
      const text='在其他标签打开时，子会话收到一条问候。'
      const response=await page.request.post(baseURL+'/api/chat',{data:{sessionId:child,text}})
      assert.equal(response.status(),202)
      const {messageId}=await response.json()
      assert(messageId)
      for(const tab of [page,peer])await seen(tab,child).waitFor()
      await snapshot('两个标签尚未阅读后台会话')
      await peer.bringToFront()
      const target=peer.locator('.session-row[data-session-id="'+child+'"]')
      await target.focus()
      assert(await target.evaluate(node=>document.hasFocus() && document.activeElement===node))
      const [marked]=await Promise.all([
        peer.waitForResponse(r=>new URL(r.url()).pathname==='/api/sessions/'+child+'/read'&&r.request().method()==='POST'),
        target.press('Enter'),
      ])
      assert.equal(marked.status(),200)
      for(const tab of [page,peer]){
        await tab.locator('.session-row.is-active[data-session-id="'+child+'"]').waitFor()
        await seen(tab,child).waitFor({state:'hidden'})
        await tab.locator('.conversation-scroll .msg.from-user[data-message-id="'+messageId+'"]').waitFor()
      }
      await snapshot('实际切换第二标签并阅读后同源标签同步清除',peer)
      await activate('main')
      await peer.locator('.session-row.is-active[data-session-id="main"]').waitFor()
      await Promise.all([page.reload(),peer.reload()])
      for(const tab of [page,peer]){
        await tab.locator('.session-row[data-session-id="'+child+'"]').waitFor()
        assert.equal(await seen(tab,child).count(),0)
      }
      const process=await restartIsolatedProduct()
      assert.notEqual(process.oldPid,process.newPid)
      await Promise.all([page.reload(),peer.reload()])
      await page.getByText('已连接',{exact:true}).first().waitFor()
      for(const tab of [page,peer]){
        await tab.locator('.session-row[data-session-id="'+child+'"]').waitFor()
        assert.equal(await seen(tab,child).count(),0)
      }
      const readBack=await read(child)
      assert.equal(readBack.filter(m=>m.id===messageId).length,1)
      await snapshot('重启后在另一会话复查后台已读未复发')
      return {child,messageId,readStatus:marked.status(),actualDocumentFocus:true,checkedTabs:2,reloaded:true,oldPID:process.oldPid,newPID:process.newPid}
    }finally{await peer.close()}
  }})

  await check({id:'TC-P1-M06',scope:'partial',title:'真实超限父会话返回413，原入口再试，真实来源权限403保留子会话收发',run:async()=>{
    const parent=await create('main','容量上界范例')
    const child=await create(parent,'容量上界范例的子会话')
    const home=process.env.SIMO_HOME
    assert(process.send && home && basename(home).startsWith('simo-five-p1-domain-environment-'),'该历史输入只能在测试进程自建临时目录中准备')
    const db=new DatabaseSync(join(home,'simo.db'))
    try {
      db.exec('PRAGMA busy_timeout=5000')
      const {sequence}=db.prepare('SELECT COALESCE(MAX(sequence),0) AS sequence FROM messages').get()
      const wrote=db.prepare(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<50001) INSERT INTO messages(id,session_id,role,text,at,status,sequence) SELECT 'm06-history-'||i,?,'agent','归档输入第'||i||'条',i,'done',i+? FROM n`).run(parent,sequence)
      assert.equal(Number(wrote.changes),50001)
      await page.getByRole('button',{name:'刷新会话',exact:true}).click()
      await activate(child)
      const open=page.getByRole('button',{name:/^显示上级会话/})
      const path='/api/sessions/'+parent+'/messages',url=baseURL+path+'?scope=all'
      const limit=page.waitForResponse(r=>r.url()===url)
      await open.click()
      const exceeded=await limit
      assert.equal(exceeded.status(),413)
      assert.equal((await exceeded.json()).error.code,'messages_too_many')
      await page.getByText('消息过多，暂不能完整加载',{exact:false}).first().waitFor()
      await snapshot('50001条真实历史的父会话返回上限提示')
      const removed=db.prepare("DELETE FROM messages WHERE session_id=? AND id GLOB 'm06-history-*' AND id!='m06-history-1'").run(parent)
      assert.equal(Number(removed.changes),50000)
      const retry=page.waitForResponse(r=>r.url()===url)
      await open.click()
      const recovered=await retry
      assert.equal(recovered.status(),200)
      assert.equal((await recovered.json()).messages.length,1)
      await messages.filter({hasText:'归档输入第1条'}).waitFor()
      await activate('main');await activate(child)
      const denied=await verifyDeniedOrigin(page,path,()=>open.click(),async()=>{
        await page.getByText('无权读取该上级会话',{exact:false}).first().waitFor()
        assert(await editor.isEnabled())
        assert.equal(await messages.filter({hasText:'归档输入第1条'}).count(),0)
      })
      await snapshot('真实403保留子会话可操作且不显示上级数据')
      const text='父会话读取受限后在本会话继续。'
      await submit(text,child)
      assert.equal((await read(child)).filter(m=>m.role==='user' && m.text===text).length,1)
      await snapshot('读取父会话被拒后仍能发送一条本地消息')
      return {inputCount:50001,limitStatus:413,recoveredStatus:200,recoveredCount:1,denied,permissionScope:'operator origin gate；单用户产品没有按会话成员绑定的角色授权'}
    }finally{db.close()}
  }})
}
