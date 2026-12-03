import assert from 'node:assert/strict'
import { setTimeout as wait } from 'node:timers/promises'

export async function run({page,baseURL,check,snapshot}) {
  const button=name=>page.getByRole('button',{name,exact:true})
  const tools=()=>page.getByRole('region',{name:'工具与能力',exact:true})
  const field=()=>page.getByRole('textbox',{name:'消息输入框'})
  const info=async()=>{
    const response=await page.request.get(baseURL+'/api/system/info')
    assert.equal(response.status(),200)
    return response.json()
  }
  const postChat=response=>response.request().method()==='POST' &&
    new URL(response.url()).pathname==='/api/chat'

  await check({id:'AC-SET-005-01',scope:'full',title:'从设置读取当前原生版本并实际使用帮助列出的快捷键',run:async()=>{
    await button('设置与系统').click()
    await button('外观与快捷键').click()
    const nativeInfo=await info()
    assert(nativeInfo.version)
    const about=page.locator('.system-card').filter({has:page.getByRole('heading',{name:'关于司墨'})})
    await about.getByText(nativeInfo.version,{exact:true}).waitFor()
    const shortcuts=page.locator('.shortcut-list')
    assert.equal(await shortcuts.locator('dt').count(),4)
    await snapshot('真实服务版本与设置显示的四组快捷键')
    await button('对话').click()

    await field().fill('你好，请核对快捷键')
    await field().press('Shift+Enter')
    assert.match(await field().inputValue(),/\n$/)
    await page.keyboard.insertText('第二行文本')
    const [sent]=await Promise.all([page.waitForResponse(postChat),field().press('ControlOrMeta+Enter')])
    assert.equal(sent.status(),202)
    assert.match(sent.request().postDataJSON().text,/快捷键\n第二行文本/)
    await page.locator('.conversation-scroll article.msg.from-user').filter({hasText:'第二行文本'}).waitFor()
    await button('停止').waitFor({state:'hidden'})

    await button('对话').focus()
    assert.equal(await field().evaluate(el=>el===document.activeElement),false)
    await page.keyboard.press('ControlOrMeta+Shift+M')
    const focused=await page.waitForFunction(()=>document.activeElement?.getAttribute('aria-label')==='消息输入框',
      null,{timeout:1000}).then(()=>true,()=>false)
    await snapshot('从导航焦点实按输入聚焦快捷键')

    await field().fill('你好，等待检查停止快捷键 QA-STOP-TARGET')
    const [started]=await Promise.all([page.waitForResponse(postChat),field().press('ControlOrMeta+Enter')])
    assert.equal(started.status(),202)
    await page.locator('.conversation-scroll article.msg.from-agent').filter({hasText:'已开始本次流式查看。'}).waitFor()
    await field().press('Escape')
    const fixture=new URL(process.env.SIMO_BASE_URL)
    assert.equal(fixture.hostname,'127.0.0.1')
    const connection=new URL('/acceptance/streams',fixture)
    let disconnected=false
    for(let attempt=0;attempt<20 && !disconnected;attempt++){
      const response=await fetch(connection,{signal:AbortSignal.timeout(1000)})
      assert.equal(response.status,200)
      disconnected=Boolean((await response.json()).TARGET?.disconnectedAt)
      if(!disconnected) await wait(50)
    }
    await snapshot('保持原生回复在途时实际按 Escape 的结果')
    if(await button('停止').isVisible()) await button('停止').click()
    const observed={nativeVersion:nativeInfo.version,sentUsingModifier:true,newlineRemained:true,focused,disconnected}
    if(!focused || !disconnected) {
      const error=new Error('快捷键行为与页面帮助不一致：输入聚焦 '+focused+'；停止原生流 '+disconnected)
      error.observed=observed
      throw error
    }
    return observed
  }})

  await check({id:'AC-SET-006-01',scope:'full',title:'从设置的数据与能力打开真实注册目录，回读本机 MCP、CLI、Skills 与目录',run:async()=>{
    await button('设置与系统').click()
    await button('数据与能力').click()
    const settings=page.getByRole('region',{name:'设置与系统',exact:true})
    const entry=settings.locator('button,a').filter({hasText:/管理.*能力|工具与能力|能力管理/})
    await snapshot('数据与能力页面所提供的实际操作')
    assert.equal(await entry.count(),1,'数据与能力必须提供一个可操作的能力管理入口')
    await entry.click()
    await tools().getByRole('heading',{name:'能力清单',exact:false}).waitFor()
    const mcp=tools().locator('.system-card-wide').filter({has:page.getByRole('heading',{name:/MCP 接入/})})
    const echoServer=mcp.locator('.capability-row').filter({hasText:'Acceptance echo'})
    await echoServer.getByRole('button',{name:'检查连接'}).click()
    await tools().getByRole('status').filter({hasText:'连接检查已完成'}).waitFor()
    await echoServer.getByRole('button',{name:'Acceptance echo启用'}).click()
    await tools().getByRole('status').filter({hasText:'MCP 服务已启用'}).waitFor()
    const query=tools().getByLabel('搜索能力')
    const manifest=[]
    for(const id of ['skill.acceptance-note','mcp.acceptance-echo.echo','cli_local_version_probe']){
      await query.fill(id)
      const fromServer=page.waitForResponse(r=>new URL(r.url()).pathname==='/api/capabilities' &&
        new URL(r.url()).searchParams.get('q')===id && r.ok())
      await button('搜索').click()
      const data=await (await fromServer).json()
      assert(data.capabilities.length>0)
      const item=data.capabilities.find(capability=>capability.id.includes(id))
      assert(item)
      await tools().getByText(item.id,{exact:true}).waitFor()
      assert.equal(item.available,true)
      manifest.push({id:item.id,available:item.available,enabled:item.enabled})
      await snapshot('能力目录状态回读 '+id)
    }
    await tools().getByRole('heading',{name:/能力目录 L0–L3/}).waitFor()
    return {entry:'设置与系统/数据与能力',manifest}
  }})
}
