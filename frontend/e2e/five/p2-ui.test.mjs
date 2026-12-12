import test from 'node:test'
import assert from 'node:assert/strict'
import {observeMinute} from './p2-ui.mjs'

function observe(wall,steady) {
  const waits=[]
  const page={waitForTimeout:async ms=>{waits.push(ms)}}
  return {waits,result:observeMinute(page,()=>wall.shift(),()=>steady.shift())}
}

test('C3 requires the entire minute when the callback arrives early',async()=>{
  const {waits,result}=observe([0,59999,60000],[0,59999.5,60000.5])
  assert.equal(await result,60000)
  assert.deepEqual(waits,[60000,1])
})
test('a wall clock advance cannot replace elapsed time',async()=>{
  const {waits,result}=observe([0,60001,60004],[0,59997,60000])
  assert.equal(await result,60004)
  assert.deepEqual(waits,[60000,3])
})
test('the exact minute is valid with no extra wait',async()=>{
  const {waits,result}=observe([0,60000],[0,60000])
  assert.equal(await result,60000)
  assert.deepEqual(waits,[60000])
})
test('C3 does not accept a stalled timer or wall clock',async()=>{
  await assert.rejects(observe([0,65000],[0,65000]).result,/exceeded/)
  await assert.rejects(observe([0,55000,59999],[0,60000,65000]).result,/exceeded/)
})
