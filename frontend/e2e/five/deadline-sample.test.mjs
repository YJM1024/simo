import assert from 'node:assert/strict'
import test from 'node:test'
import vm from 'node:vm'
import {installDeadlineSampler} from './deadline-sample.mjs'

function browserClock() {
  let now=100, mutation, timer, frame
  const window={}
  vm.runInNewContext('('+installDeadlineSampler.toString()+')()',{
    window, document:{}, performance:{now:()=>now,timeOrigin:1_800_000},
    MutationObserver:class { constructor(callback){mutation=callback} observe(){} disconnect(){} },
    setTimeout:callback=>{ timer=callback;return 1 }, clearTimeout:()=>{},
    requestAnimationFrame:callback=>{ frame=callback;return 2 }, cancelAnimationFrame:()=>{},
  })
  return {sample:window.simoDeadlineSample,
    advanceTo(t){now=t},
    changedAt(t){now=t;mutation()},
    timerAt(t){now=t;timer()},
    frameAt(t){now=t;frame()},
  }
}

test('host wakeup uses the browser clock and retains measured latency',async()=>{
  const clock=browserClock()
  let wake
  const observed=clock.sample(100,2000,()=>true,Boolean,epoch=>{
    assert.equal(epoch,1_802_100)
    return new Promise(resolve=>{wake=resolve})
  })
  clock.advanceTo(2113)
  wake(0)
  const receipt=await observed
  assert.equal(receipt.via,'host')
  assert.equal(receipt.lagMs,13)
  assert.equal(receipt.sampledEpochMs,1_802_113)
})

test('an early host notification cannot cut short the observation window',async()=>{
  const clock=browserClock()
  let state=true
  const observed=clock.sample(100,2000,()=>state,Boolean,async()=>{})
  clock.advanceTo(2099)
  await Promise.resolve()
  state=false
  clock.timerAt(2100)
  await assert.rejects(observed,/"validAfterMs":null/)
})

test('a host notification cannot certify a state that first becomes valid too late',async()=>{
  const clock=browserClock()
  let state=false
  const observed=clock.sample(100,2000,()=>state,Boolean,async()=>{})
  clock.advanceTo(2101)
  state=true
  await assert.rejects(observed,/"validAfterMs":2001/)
})

test('a frame at the exact deadline wins over a coalesced timer and stale callbacks do not read again',async()=>{
  const clock=browserClock()
  let state=false, reads=0
  const observed=clock.sample(100,2000,()=>{reads++;return state},Boolean)
  clock.timerAt(2099)
  state=true
  clock.frameAt(2100)
  const receipt=await observed
  assert.equal(receipt.via,'frame')
  assert.equal(receipt.lagMs,0)
  assert.equal(receipt.validAfterMs,2000)
  const atFinish=reads
  clock.timerAt(2179)
  clock.changedAt(2180)
  clock.frameAt(2181)
  assert.equal(reads,atFinish)
})

test('a frame cannot turn a late UI change into an on-time observation',async()=>{
  const clock=browserClock()
  let state=false
  const observed=clock.sample(100,2000,()=>state,Boolean)
  clock.frameAt(2099)
  state=true
  clock.frameAt(2101)
  await assert.rejects(observed,/"validAfterMs":2001/)
})

test('a late wakeup retains the measured lag even when the state was already valid',async()=>{
  const clock=browserClock()
  const observed=clock.sample(100,2000,()=>true,Boolean)
  clock.frameAt(2179)
  const receipt=await observed
  assert.equal(receipt.lagMs,79)
  assert.equal(receipt.sampledEpochMs,1_802_179)
  assert.equal(receipt.validAfterMs,0)
})

test('a late browser timer accepts a state that was already observed within the original deadline',async()=>{
  const clock=browserClock()
  let state=false
  const observed=clock.sample(100,500,()=>state,Boolean)
  state=true
  clock.changedAt(597)
  clock.timerAt(606)
  const receipt=await observed
  assert.equal(receipt.triggerEpochMs,1_800_100)
  assert.equal(receipt.validAfterMs,497)
  assert.equal(receipt.lagMs,6)
})

test('a state arriving after the deadline fails even if it is present when the timer eventually runs',async()=>{
  const clock=browserClock()
  let state=false
  const observed=clock.sample(100,500,()=>state,Boolean)
  state=true
  clock.changedAt(601)
  clock.timerAt(606)
  await assert.rejects(observed,/"validAfterMs":501/)
})

test('the last recovery must still be on time when a previously valid state disappears',async()=>{
  const clock=browserClock()
  let state=true
  const observed=clock.sample(100,500,()=>state,Boolean)
  state=false
  clock.changedAt(599)
  state=true
  clock.changedAt(602)
  clock.timerAt(603)
  await assert.rejects(observed,/"validAfterMs":502/)
})
