import assert from 'node:assert/strict'

export async function run({ page, check, snapshot }) {
  const context = page.context()
  const composer = page.getByRole('textbox', { name: '消息输入框' })
  const card = page.locator('.conversation-scroll [data-kind="card"]').filter({ hasText: '签收回执' })
  const create = page.getByRole('button', { name: '新建会话', exact: true }).first()
  const selected = page.locator('.session-row.is-active')
  const log = []
  page.on('response', async response => {
    const url = new URL(response.url())
    if (url.pathname !== '/api/messages' || response.status() !== 200) return
    const data = await response.json().catch(() => null)
    if (data?.messages) log.push({ session: url.searchParams.get('sessionId'), messages: data.messages })
  })
  let session, receiptId
  const original = '请发一张回执表单，让我填写签收人。'
  await check({id:'AC-CONV-004-02',scope:'partial',title:'复制原文、离线提交保留签收人、联网重试并取得已提交回执',run:async()=>{
    await page.locator('.session-row[data-session-id="main"] .session-title').click()
    await page.locator('.session-row.is-active[data-session-id="main"]').waitFor()
    session = await selected.getAttribute('data-session-id')
    await composer.fill(original)
    await composer.press('Enter')
    await card.getByLabel('签收人').waitFor({timeout:30000})
    receiptId = await card.locator('xpath=ancestor::article[1]').getAttribute('data-message-id')
    const own = page.locator('.conversation-scroll article.from-user').filter({hasText:original})
    await context.grantPermissions(['clipboard-read','clipboard-write'], {origin: new URL(page.url()).origin})
    const copy = own.getByRole('button',{name:'复制消息'})
    await copy.click()
    await copy.filter({hasText:'已复制'}).waitFor()
    assert.equal(await page.evaluate(()=>navigator.clipboard.readText()),original)
    await card.getByLabel('签收人').fill('杨师傅')
    await context.setOffline(true)
    try {
      await card.getByRole('button',{name:'确认'}).click()
      await card.getByRole('alert').waitFor()
      assert.equal(await card.getByRole('alert').count(),1)
      assert.equal(await card.getByLabel('签收人').inputValue(),'杨师傅')
      await snapshot('断网后回执保留已填签收人')
    } finally {
      await context.setOffline(false)
    }
    await card.getByRole('button',{name:'重试'}).click()
    await card.locator('.state').filter({hasText:'submitted'}).waitFor()
    assert.equal(await card.getByRole('alert').count(),0)
    await snapshot('恢复网络原卡提交成功')
    return {session,receiptId,clipboard:'原文一致',failure:'浏览器原生断网；未合成 HTTP 500',model:'scripted-loopback'}
  }})
  await check({id:'AC-CONV-004-03',scope:'partial',title:'刷新后回执与普通消息可见，子会话查阅上级卡片只能读取',run:async()=>{
    assert(session && receiptId)
    await page.reload()
    await card.locator('.state').filter({hasText:'submitted'}).waitFor()
    assert(log.some(entry=>entry.session===session && entry.messages.some(msg=>msg.id===receiptId)))
    assert(log.filter(entry=>entry.session===session).every(entry=>entry.messages.every(msg=>['user','agent','assistant'].includes(msg.role))))
    assert.equal(await page.locator('.conversation-scroll [contenteditable="true"]').count(),0)
    await create.click()
    await page.locator('.session-row.is-active:not([data-session-id="main"])').waitFor()
    await page.getByRole('button',{name:/显示上级会话/}).click()
    await card.getByLabel('签收人').waitFor()
    assert.equal(await card.getByLabel('签收人').isDisabled(),true)
    assert.equal(await card.getByRole('button',{name:'取消'}).isDisabled(),true)
    assert.equal(await card.getByRole('button',{name:'确认'}).isDisabled(),true)
    assert.equal(await card.locator('xpath=ancestor::article[1]').getAttribute('data-session-id'),session)
    await snapshot('子会话查阅上级已提交回执')
    return {session,receiptId,child:await selected.getAttribute('data-session-id'),model:'scripted-loopback',observed:'从网页正常取数的消息角色与祖先卡片不可提交'}
  }})
}
