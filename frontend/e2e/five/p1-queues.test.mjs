import assert from 'node:assert/strict'
import test from 'node:test'
import {predecessorSample} from './p1-queues.mjs'

const done={type:'task.updated',data:{id:'parent',sessionId:'current',status:'done',finishedAt:1500}}

test('arm exactly once from the matching completion before HTTP resolves',async()=>{
  const calls=[]
  const watch=predecessorSample('current','parent',async triggerEpochMs=>{
    calls.push(triggerEpochMs)
    return {triggerEpochMs}
  })
  for(const patch of [{id:'other'},{sessionId:'other'},{status:'running'},{finishedAt:0}])
    watch.event({...done,data:{...done.data,...patch}})
  assert.deepEqual(calls,[])
  watch.event(done)
  watch.event(done)
  assert.deepEqual(calls,[1500])
  assert.equal((await watch.confirmed(1500)).source,'websocket')
  assert.deepEqual(calls,[1500])
})

test('the HTTP path retains the persisted timestamp when it is the first observation',async()=>{
  const watch=predecessorSample('current','parent',async triggerEpochMs=>({triggerEpochMs}))
  const receipt=watch.confirmed(1500)
  watch.event(done)
  assert.deepEqual(await receipt,{triggerEpochMs:1500,source:'http'})
})

test('never replace a failed event sample or accept a conflicting readback',async()=>{
  const failure=predecessorSample('current','parent',async()=>{throw Error('late sample')})
  failure.event(done)
  await assert.rejects(failure.confirmed(1500),/late sample/)
  const mismatch=predecessorSample('current','parent',async triggerEpochMs=>({triggerEpochMs}))
  mismatch.event(done)
  await assert.rejects(mismatch.confirmed(1501),/disagrees/)
})
