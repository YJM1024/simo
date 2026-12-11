import assert from 'node:assert/strict'

// Forward a real operator-gate response through the initiating Chrome request.
// Use this only with the isolated loopback product server.
export async function verifyDeniedOrigin(page, pathname, initiate, verifyHiddenData) {
  const matches = url => url.pathname === pathname
  let body, problem
  async function forward(route) {
    try {
      const headers = await route.request().allHeaders()
      const remote = await route.fetch({headers:{...headers,origin:'http://acceptance.invalid'}})
      body = await remote.json()
      await route.fulfill({response:remote})
    } catch (error) {
      problem = error
      await route.abort().catch(()=>{})
    }
  }
  await page.route(matches,forward)
  try {
    const observed = page.waitForResponse(response=>matches(new URL(response.url())),{timeout:8000}).catch(()=>null)
    await initiate()
    const response = await observed
    if (problem) throw problem
    assert(response,'浏览器没有收到生产端点响应 '+pathname)
    assert.equal(response.status(),403)
    assert.equal(body?.code,'origin_denied')
    await verifyHiddenData(body.error)
    return {path:pathname,status:response.status(),code:body.code}
  } finally {
    await page.unroute(matches,forward)
  }
}
