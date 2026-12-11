import { afterAll, afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { setupServer } from 'msw/node'
import App from './app'
import { appHandlers, createSnapshot, MockWebSocket } from './App.test-utils'
import { invalidateSessionListCache } from './api'

const server=setupServer()
const row={id:'schedule-1',sessionId:'main',title:'每日回顾',trigger:{type:'daily',expr:'09:00',timezone:'Asia/Shanghai'},prompt:'整理昨日进展',enabled:true,nextRunAt:1796300000000,lastRunAt:1796290000000,lastStatus:'failed',runCount:2}
let schedules=[{...row}]
let failScheduleRead=false,failCreate=false,failPatch=false,failDelete=false
beforeAll(()=>{vi.stubGlobal('WebSocket',MockWebSocket);server.listen()})
beforeEach(()=>{
  localStorage.clear();invalidateSessionListCache();schedules=[{...row}];failScheduleRead=false;failCreate=false;failPatch=false;failDelete=false
  const snap=createSnapshot()
  server.use(...appHandlers(snap),
    http.get('/api/schedules',()=>failScheduleRead?HttpResponse.json({error:'读取失败'},{status:500}):HttpResponse.json({ok:true,schedules})),
    http.post('/api/schedules',async({request})=>{if(failCreate)return HttpResponse.json({error:'创建失败'},{status:500});const input=await request.json() as typeof row;schedules.push({...row,...input,id:'schedule-new',lastStatus:'',runCount:0});return HttpResponse.json({ok:true,schedule:schedules.at(-1)},{status:201})}),
    http.patch('/api/schedules/:id',async({params,request})=>{if(failPatch)return HttpResponse.json({error:'修改失败'},{status:500});const input=await request.json() as Partial<typeof row>;const i=schedules.findIndex(s=>s.id===params.id);if(i>=0)schedules[i]={...schedules[i],...input,trigger:input.trigger??schedules[i].trigger};return HttpResponse.json({ok:true,schedule:schedules[i]})}),
    http.post('/api/schedules/:id/run-now',()=>HttpResponse.json({ok:true,scheduleId:'schedule-1'})),
    http.delete('/api/schedules/:id',({params})=>{if(failDelete)return HttpResponse.json({error:'删除失败'},{status:500});schedules=schedules.filter(s=>s.id!==params.id);return HttpResponse.json({ok:true})}),
    http.get('/api/metrics',({request})=>{const range=new URL(request.url).searchParams.get('range')??'7d';return HttpResponse.json({range,timezone:'Asia/Shanghai',from:1795700000000,to:1796300000000,partialToday:true,totals:{turns:1,messages:2,tasks:2,failures:1,promptTokens:12,completionTokens:8,reasoningTokens:3,totalTokens:23,ttftP50Ms:80,ttftP90Ms:120,durationP50Ms:250,durationP90Ms:400},series:[{date:'2026-12-03',messages:2,turns:1,tasks:2,totalTokens:23,failures:1}],availability:{replySpeed:'ready',ttft:'ready',taskQuality:'ready',tokens:'ready'},kpis:{tokens:{total:23,prompt:12,completion:8,reasoning:3},topics:{newSessions:1,activeSessions:1},messages:{total:2,user:1,agent:1},sessions:{total:1,active:1,archived:0},reply:{p50:250,p90:400,sample:1},ttft:{p50:80,p90:120,sample:1}},taskQuality:{completionRate:{value:0.5,numerator:1,denominator:2},firstPassRate:{value:1,numerator:1,denominator:1},reworkRate:{value:0,numerator:0,denominator:2},response:{p50:10,p90:20,sample:2}},tables:{tokensByModel:[],tokensBySession:[],messagesByRole:[],messagesBySession:[],sessions:[],tasksBySession:[],latencySamples:[]}})}),
  )
})
afterEach(()=>{server.resetHandlers();vi.restoreAllMocks()})
afterAll(()=>{server.close();vi.unstubAllGlobals()})
const nav=()=>within(screen.getByRole('navigation',{name:'页面'}))

it('从工作台进入调度，发现失败回执、重试、打开会话并完成任务 CRUD',async()=>{
  vi.spyOn(window,'confirm').mockReturnValue(true)
  render(<App />)
  await screen.findByText('主会话消息')
  await nav().getByRole('button',{name:'调度'}).click()
  const schedule=screen.getByRole('region',{name:'调度任务'})
  await within(schedule).findByText('每日回顾')
  const existing=within(schedule).getByText('每日回顾').closest('article')!
  expect(within(existing).getByRole('alert')).toHaveTextContent('通知已写入关联会话')
  fireEvent.click(within(existing).getByRole('button',{name:'重试'}))
  await screen.findByText('已触发运行；执行结果会显示在最近状态中')
  fireEvent.click(within(existing).getByRole('button',{name:'查看执行通知'}))
  expect(await screen.findByRole('region',{name:'对话'})).toBeTruthy()
  await nav().getByRole('button',{name:'调度'}).click()
  fireEvent.change(screen.getByLabelText('名称'),{target:{value:'每周归档'}})
  fireEvent.change(screen.getByLabelText('执行内容'),{target:{value:'整理本周记录'}})
  fireEvent.click(screen.getByRole('button',{name:'创建任务'}))
  await screen.findByText('每周归档')
  const created=within(screen.getByText('每周归档').closest('article')!)
  fireEvent.click(created.getByRole('button',{name:'编辑'}))
  fireEvent.change(created.getByLabelText('名称'),{target:{value:'每周归档修订'}})
  fireEvent.click(created.getByRole('button',{name:'保存修改'}))
  await screen.findByText('每周归档修订')
  const revised=within(screen.getByText('每周归档修订').closest('article')!)
  fireEvent.click(revised.getByRole('button',{name:'暂停'}))
  await screen.findByText('已暂停')
  fireEvent.click(revised.getByRole('button',{name:'删除'}))
  await waitFor(()=>expect(screen.queryByText('每周归档修订')).toBeNull())
  expect(schedules.map(s=>s.id)).toEqual(['schedule-1'])
  expect(nav().getByRole('button',{name:'调度'})).toHaveClass('is-active')
})

it('真实工作台指标支持分位数、窗口对比、阈值配置和可复核导出入口',async()=>{
  const blobUrl=vi.spyOn(URL,'createObjectURL').mockReturnValue('blob:metrics-export')
  vi.spyOn(URL,'revokeObjectURL').mockImplementation(()=>undefined)
  const download=vi.spyOn(HTMLAnchorElement.prototype,'click').mockImplementation(()=>undefined)
  render(<App />);await screen.findByText('主会话消息')
  await nav().getByRole('button',{name:'工作台'}).click()
  const dashboard=await screen.findByRole('region',{name:'指标仪表盘'})
  expect(await within(dashboard).findByText('80ms / 120ms')).toBeTruthy()
  expect(within(dashboard).getByText(/完成率 50.0% \(1\/2\)/)).toBeTruthy()
  fireEvent.click(within(dashboard).getByRole('button',{name:'对比周期'}))
  await within(dashboard).findByRole('table',{name:'指标窗口对比'})
  fireEvent.change(within(dashboard).getByLabelText('告警指标'),{target:{value:'ttftP90'}})
  fireEvent.change(within(dashboard).getByLabelText('告警阈值'),{target:{value:'1'}})
  expect(within(dashboard).getByRole('alert')).toHaveTextContent('TTFT p90达到告警阈值')
  const exportButton=within(dashboard).getByRole('button',{name:'导出 CSV'})
  expect(exportButton).toBeEnabled()
  fireEvent.click(exportButton)
  expect(blobUrl).toHaveBeenCalledOnce()
  expect(blobUrl.mock.calls[0][0]).toBeInstanceOf(Blob)
  expect(download).toHaveBeenCalledOnce()
  expect(localStorage.getItem('simo.metrics.alertMetric')).toBe('ttftP90')
  expect(localStorage.getItem('simo.metrics.failureAlert')).toBe('1')
})

it('调度接口读取、创建、编辑与删除失败均可见并恢复',async()=>{
  vi.spyOn(window,'confirm').mockReturnValue(true)
  failScheduleRead=true
  render(<App />);await screen.findByText('主会话消息')
  await nav().getByRole('button',{name:'调度'}).click()
  const region=screen.getByRole('region',{name:'调度任务'})
  await waitFor(()=>expect(within(region).getAllByRole('alert').some(el=>el.textContent?.includes('请求失败（500）'))).toBe(true))
  failScheduleRead=false
  fireEvent.click(within(region).getByRole('button',{name:'重试'}))
  await within(region).findByText('每日回顾')

  failCreate=true
  fireEvent.change(within(region).getByLabelText('名称'),{target:{value:'重试创建'}})
  fireEvent.change(within(region).getByLabelText('执行内容'),{target:{value:'读取接口失败后恢复'}})
  fireEvent.click(within(region).getByRole('button',{name:'创建任务'}))
  await waitFor(()=>expect(within(region).getAllByRole('alert').some(el=>el.textContent?.includes('请求失败（500）'))).toBe(true))
  failCreate=false
  fireEvent.click(within(region).getByRole('button',{name:'创建任务'}))
  await within(region).findByText('重试创建')

  const card=within(region).getByText('重试创建').closest('article')!
  failPatch=true
  fireEvent.click(within(card).getByRole('button',{name:'编辑'}))
  fireEvent.change(within(card).getByLabelText('名称'),{target:{value:'重试创建修订'}})
  fireEvent.click(within(card).getByRole('button',{name:'保存修改'}))
  await waitFor(()=>expect(within(region).getAllByRole('alert').some(el=>el.textContent?.includes('请求失败（500）'))).toBe(true))
  failPatch=false
  fireEvent.click(within(card).getByRole('button',{name:'保存修改'}))
  await within(region).findByText('重试创建修订')

  failDelete=true
  const revised=within(region).getByText('重试创建修订').closest('article')!
  fireEvent.click(within(revised).getByRole('button',{name:'删除'}))
  await waitFor(()=>expect(within(region).getAllByRole('alert').some(el=>el.textContent?.includes('请求失败（500）'))).toBe(true))
  failDelete=false
  fireEvent.click(within(revised).getByRole('button',{name:'删除'}))
  await waitFor(()=>expect(within(region).queryByText('重试创建修订')).toBeNull())
})
