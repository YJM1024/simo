// Install in a real browser document. All timestamps use the browser clock.
export function installDeadlineSampler() {
  window.simoDeadlineSample = (trigger, delay, read, accepts, wakeHost) => {
    const target = trigger + delay
    const armed = performance.now()
    if (!Number.isFinite(trigger) || trigger < 0 || armed >= target) {
      throw new Error('Deadline sampler was armed too late: ' + JSON.stringify({trigger, delay, armed, target}))
    }
    return new Promise((resolve, reject) => {
      let validSince = null
      let timer, animation, finished = false
      const track = () => {
        const state = read()
        if (!accepts(state)) validSince = null
        else if (validSince === null) validSince = performance.now()
        return state
      }
      // A browser may coalesce timers while still painting frames. Use the
      // first wakeup at or after the deadline and retain the actual read time.
      const sample = via => {
        if (finished) return
        finished = true
        observe.disconnect()
        if (animation !== undefined) cancelAnimationFrame(animation)
        clearTimeout(timer)
        const state = track()
        const actual = performance.now()
        const result = {via, triggerEpochMs:performance.timeOrigin + trigger, delayMs:delay,
          sampledEpochMs:performance.timeOrigin + actual, lagMs:actual - target,
          armedAfterMs:armed - trigger, validAfterMs:validSince === null ? null : validSince - trigger, state}
        if (validSince === null || validSince > target) reject(new Error('State did not meet its deadline: ' + JSON.stringify(result)))
        else resolve(result)
      }
      const observe = new MutationObserver(() => {
        if (finished) return
        if (performance.now() >= target) sample('mutation')
        else track()
      })
      const frame = () => {
        if (finished) return
        if (performance.now() >= target) return sample('frame')
        track()
        animation = requestAnimationFrame(frame)
      }
      const timeout = () => {
        if (finished) return
        const remaining = target - performance.now()
        if (remaining > 0) timer = setTimeout(timeout, remaining)
        else sample('timer')
      }
      track()
      if (typeof requestAnimationFrame === 'function') animation = requestAnimationFrame(frame)
      observe.observe(document, {subtree:true, childList:true, attributes:true, characterData:true})
      timer = setTimeout(timeout, target - performance.now())
      // Only the document's monotonic clock determines eligibility. A host
      // wakeup can prompt a read, never supply a timestamp or replace a state.
      if (wakeHost) wakeHost(performance.timeOrigin + target).then(() => {
        if (!finished && performance.now() >= target) sample('host')
      }).catch(reject)
    })
  }
}

export async function responseEpochMs(page, response) {
  const timing = response.request().timing()
  if (timing.startTime > 0 && timing.responseStart >= 0) return timing.startTime + timing.responseStart

  // Chromium can omit protocol timings on a controlled 500 response.
  // Read the browser's actual resource start; neither UI readiness nor this
  // later retrieval supplies the response timestamp.
  const handle = await page.waitForFunction(({url,status}) => {
    const entry = performance.getEntriesByName(url,'resource').findLast(item =>
      item.initiatorType === 'fetch' && item.responseStatus === status && item.responseStart > 0)
    return entry && performance.timeOrigin + entry.responseStart
  },{url:response.url(),status:response.status()},{timeout:500})
  try { return await handle.jsonValue() } finally { await handle.dispose() }
}

// Capture the trusted browser click instead of measuring from a completed
// Playwright command or from a later focus/layout change.
export async function clickEpochMs(locator) {
  await locator.evaluate(node=>{
    delete window.simoDeadlineClick
    node.addEventListener('click',event=>{
      if(event.isTrusted) window.simoDeadlineClick = performance.timeOrigin + event.timeStamp
    },{once:true,capture:true})
  })
  await locator.click()
  const at=await locator.page().evaluate(()=>window.simoDeadlineClick)
  if (!Number.isFinite(at)) throw new Error('The selected control received no trusted click')
  return at
}
