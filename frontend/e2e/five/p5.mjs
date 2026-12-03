import assert from 'node:assert/strict'

export async function run({ page, context, check, snapshot }) {
  const stamp = Date.now().toString(36)
  const marker = '石竹' + stamp
  const first = 'Atlas-' + stamp
  const second = 'Borealis-' + stamp
  const dialog = page.getByRole('dialog', { name: '记忆' })
  const button = (name) => page.getByRole('button', { name, exact: true })
  const tab = async (name) => {
    if (!await dialog.isVisible()) await button('记忆').click()
    await dialog.getByRole('button', { name, exact: true }).click()
  }
  const close = async () => { if (await dialog.isVisible()) await button('关闭记忆').click() }
  let sessionId
  const send = async text => {
    await close()
    const chat = page.getByRole('textbox', { name: '消息输入框' })
    await page.locator('aside.inspector[data-session="'+sessionId+'"]').waitFor()
    await button('停止').waitFor({state:'hidden',timeout:30000})
    const sessionMessages=page.locator('.conversation-scroll [data-session-id="'+sessionId+'"]')
    const previous = await sessionMessages.and(page.locator('.from-agent')).count()
    const accepted=page.waitForResponse(response=>response.request().method()==='POST' &&
      new URL(response.url()).pathname==='/api/chat' &&
      response.request().postDataJSON().sessionId===sessionId,{timeout:35000})
    await chat.fill(text)
    const [response]=await Promise.all([accepted,button('发送').click({timeout:30000})])
    assert.equal(response.status(),202)
    await sessionMessages.and(page.locator('.from-user')).filter({ hasText:text }).waitFor()
    await sessionMessages.and(page.locator('.from-agent')).nth(previous).locator('.msg-text')
      .filter({hasText:/\S/}).waitFor({timeout:30000})
    await button('停止').waitFor({state:'hidden',timeout:30000})
  }
  await check({id:'AC-MEM-001-01',scope:'full',title:'通过对话写入记忆并按作用域检索同一条事实',run:async()=>{
    await page.locator('aside.inspector[data-session="main"]').waitFor()
    const existing = await page.locator('.session-row[data-session-id]').evaluateAll(rows => rows.map(row => row.dataset.sessionId))
    await button('新建会话').first().click()
    const selected=page.locator('.session-row[aria-current="page"]:not([data-session-id="main"])')
    await selected.waitFor()
    sessionId=await selected.getAttribute('data-session-id')
    assert.ok(sessionId && !existing.includes(sessionId),'新建草稿必须有独立的会话标识')
    await page.locator('aside.inspector[data-session="'+sessionId+'"]').waitFor()
    await send('记住：' + marker + ' 我的项目代号是 ' + first + '。')
    await tab('条目')
    const input = dialog.getByRole('textbox', { name: '记忆关键词' })
    await dialog.getByLabel('记忆作用域').selectOption('global')
    await input.fill(marker)
    await button('搜索').click()
    const item=dialog.getByRole('list',{name:'记忆条目'}).getByRole('listitem').filter({hasText:first})
    await item.waitFor()
    const observed = await item.innerText()
    assert.match(observed,/全局/)
    assert.match(observed,/用户/)
    assert.match(observed,/v\d+/)
    await snapshot('记忆作用域与搜索结果')
    return { observed }
  }})
  await check({id:'AC-MEM-001-02',scope:'partial',title:'搜索空结果、浏览器离线及恢复后重新读取',run:async()=>{
    await tab('条目')
    await dialog.getByLabel('记忆关键词').fill('未保存的内容'+stamp)
    await button('搜索').click()
    await dialog.getByText('没有匹配的记忆。').waitFor()
    await snapshot('记忆搜索空结果')
    await close()
    try {
      await context.setOffline(true)
      await tab('条目')
      await dialog.getByRole('alert').first().waitFor()
      await snapshot('记忆离线错误')
    } finally {
      await context.setOffline(false)
    }
    const errors=dialog.getByRole('button',{name:'重试'})
    const failedReads=await errors.count()
    for(let i=0;i<failedReads;i++) await errors.first().click()
    await dialog.getByLabel('记忆作用域').waitFor()
    await dialog.getByRole('list',{name:'记忆条目'}).waitFor()
  }})
  await check({id:'AC-MEM-004-01',scope:'partial',title:'从本会话召回已登记事实并查看来源',run:async()=>{
    await tab('召回')
    await dialog.getByLabel('召回问题').fill(marker)
    await button('查询召回').click()
    const result=dialog.getByRole('listitem').filter({hasText:first}).first()
    await result.waitFor()
    assert.match(await result.innerText(),/来源\s+\S+/)
    const mode=await dialog.getByText(/召回模式 R[12]/).innerText()
    if (process.env.SIMO_EXPECT_RECALL_MODE) assert.ok(mode.includes('召回模式 '+process.env.SIMO_EXPECT_RECALL_MODE))
    await snapshot('记忆召回与引用')
    return {mode,citation:await result.innerText()}
  }})
  await check({id:'AC-MEM-003-01',scope:'full',title:'同一事实的两个版本保留在同一争议记录',run:async()=>{
    await send('改成：' + marker + ' 我的项目代号是 ' + second + '。')
    await tab('争议')
    const conflict=dialog.locator('.memory-content > ul > li').filter({hasText:first}).filter({hasText:second}).first()
    await conflict.waitFor()
    assert.match(await conflict.innerText(),/有争议/)
    await snapshot('记忆争议保留双方')
  }})
  await check({id:'AC-MEM-005-01',scope:process.env.SIMO_EXPECT_VECTOR==='1'?'full':'partial',title:'检查向量索引状态并从本会话执行巩固',run:async()=>{
    await tab('迁移与索引')
    await dialog.getByText('向量索引',{exact:true}).waitFor()
    const vector=await dialog.locator('dt').filter({hasText:'向量索引'}).evaluate(el=>el.nextElementSibling.textContent)
    await tab('向量与巩固')
    const action=dialog.getByRole('button',{name:'巩固本会话'})
    await action.waitFor()
    assert.ok(await action.isEnabled(),'当前部署关闭了本会话巩固')
    await action.click()
    await dialog.getByText(/巩固处理结果/).waitFor()
    await snapshot('本会话巩固结果')
    const result=await dialog.locator('.memory-content').innerText()
    if (process.env.SIMO_EXPECT_VECTOR==='1') {
      assert.ok(vector.includes('已启用'))
      await tab('迁移与索引')
      await button('重建记忆索引').click()
      await dialog.getByText(/已重建索引/).waitFor()
      await tab('召回')
      await dialog.getByLabel('召回问题').fill(marker)
      await button('查询召回').click()
      await dialog.getByText(/本次向量候选 [1-9]\d* 条/).waitFor()
      await snapshot('实际向量召回候选')
    }
    return {vector,result}
  }})
  await check({id:'AC-MEM-002-01',scope:process.env.SIMO_EXPECT_SCOPED_OWNER==='1'?'full':'partial',title:'查看实体关系和该实体的金字塔摘要',run:async()=>{
    await tab('实体与关系')
    const entity=dialog.getByLabel('记忆实体')
    await entity.waitFor()
    assert.ok(await entity.inputValue())
    await entity.selectOption('ent-global')
    await dialog.getByRole('heading',{name:'关系',exact:true}).waitFor()
    await dialog.getByLabel('摘要层级').selectOption('0')
    await dialog.getByLabel('摘要视角').selectOption('what_happened')
    await dialog.getByRole('listitem').filter({hasText:first}).waitFor()
    await snapshot('本次记忆的实体摘要')
    await dialog.getByLabel('摘要层级').selectOption('1')
    await dialog.getByLabel('摘要视角').selectOption('what_is')
    await dialog.getByText('正在读取记忆…').waitFor({state:'hidden'}).catch(async()=> {
      await page.waitForFunction(()=>!document.querySelector('.memory-content')?.innerText.includes('正在读取记忆'))
    })
    assert.equal(await dialog.getByRole('alert').count(),0)
    await snapshot('记忆实体关系与层级')
    if (process.env.SIMO_EXPECT_SCOPED_OWNER==='1') {
      await entity.selectOption('ent-domain-session-'+sessionId)
      const responsibility=dialog.getByRole('listitem').filter({hasText:'负责人'}).filter({hasText:'司墨'}).first()
      await responsibility.waitFor()
      await snapshot('工作会话记忆的智能体负责人关系')
    }
    return {entity:await entity.locator('option:checked').innerText(),body:await dialog.locator('.memory-content').innerText()}
  }})
  await check({id:'AC-MEM-006-01',scope:'partial',title:'重新构建索引后查看迁移与索引一致性',run:async()=>{
    await tab('迁移与索引')
    await button('重建记忆索引').click()
    await dialog.getByText(/已重建索引/).waitFor()
    const stat=term=>dialog.locator('dt').filter({hasText:term}).evaluate(el=>el.nextElementSibling.textContent)
    assert.equal(await stat('待迁移条目'),'0')
    assert.equal(await stat('待索引条目'),'0')
    assert.ok(Number(await stat('已索引条目'))>0)
    assert.notEqual(await stat('最近重建'),'尚无记录')
    await snapshot('迁移与索引重建结果')
    return {fields:await dialog.locator('dl').innerText()}
  }})
  for (const [id, name, ready] of [
    ['AC-MEM-002-02','实体与关系',() => dialog.getByLabel('记忆实体')],
    ['AC-MEM-003-02','争议',() => dialog.getByText(second,{exact:false}).first()],
    ['AC-MEM-004-02','召回',() => dialog.getByText(/召回模式/)],
    ['AC-MEM-005-02','向量与巩固',() => dialog.getByText(/本会话自动巩固/)],
    ['AC-MEM-006-02','迁移与索引',() => dialog.getByText('已索引条目',{exact:true})],
  ]) {
    await check({ id, scope:'partial', title:name+'数据不可用时给出错误，可从页面重试', run:async()=>{
      await close()
      try {
        await context.setOffline(true)
        await tab(name)
        if (name==='召回') {
          await dialog.getByLabel('召回问题').fill(marker)
          await button('查询召回').click()
        }
        await dialog.getByRole('alert').first().waitFor()
        await snapshot(name+'离线错误')
      } finally {
        await context.setOffline(false)
      }
      await dialog.getByRole('button',{name:'重试'}).first().click()
      await ready().waitFor()
      await snapshot(name+'恢复读取')
    }})
  }

}
