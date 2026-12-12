// Expected case receipts for each separately executable browser module. Repeated AC IDs use the case title.
// The restart variants have distinct browser steps even when they load the same source module.
const current = {
  "p1": [
    "AC-CONV-001-01", "AC-CONV-002-01", "AC-CONV-003-01", "AC-CONV-001-04",
    "AC-CONV-003-03", "AC-CONV-007-02", "AC-CONV-008-03", "AC-CONV-009-01",
    "AC-CONV-009-07", "AC-CONV-009-10", "AC-CONV-001-05", "AC-CONV-009-17",
    "AC-CONV-011-01", "AC-CONV-007-01", "AC-CONV-011-05", "AC-CONV-011-03",
    "AC-CONV-011-04", "AC-CONV-011-06",
  ],
  "p1-ancestor": [
    "AC-CONV-007-01", "AC-CONV-007-02",
  ],
  "p1-batch": [
    "AC-CONV-009-02",
  ],
  "p1-content": [
    "AC-CONV-004-02", "AC-CONV-004-03",
  ],
  "p1-contract-tail": [
    "AC-SYNC-002-02",
  ],
  "p1-counts": [
    "AC-CONV-001-05",
  ],
  "p1-domain-environment": [
    "TC-P1-M02", "TC-P1-M01", "TC-P1-M04", "TC-P1-M08",
    "TC-P1-M06",
  ],
  "p1-navigation": [
    ["AC-CONV-001-03","主会话无归档入口，普通会话能够归档，根行仍处于启用状态"], ["AC-CONV-001-03","根会话归档返回409及固定错误码，普通子会话能正常归档并重复恢复"], "AC-CONV-001-04", "AC-SYNC-003-01",
  ],
  "p1-overview": [
    "AC-CONV-008-01", "AC-CONV-008-03",
  ],
  "p1-persistence": [
    "AC-CONV-002-01",
  ],
  "p1-persistence-restart": [
    "AC-CONV-002-01",
  ],
  "p1-progress": [
    "AC-CONV-011-02", "AC-CONV-011-05", "AC-CONV-011-03",
  ],
  "p1-queues": [
    "AC-CONV-009-03", "AC-CONV-009-14", "AC-CONV-009-15",
  ],
  "p1-rail": [
    "AC-CONV-009-01", "AC-CONV-009-08", "AC-FILE-001-01", "AC-CONV-004-01",
  ],
  "p1-resilience": [
    "AC-CONV-002-02", "AC-CONV-005-02", ["AC-CONV-008-01","本会话概览的目标、输入及任务和当前修订真实可见，与该会话正式投影的版本一致"], ["AC-CONV-008-01","同会话中止回复后，未切走前的右栏与这次正式读取的当前修订相同"],
    "AC-CONV-008-04", "AC-CONV-001-02",
  ],
  "p1-search": [
    "AC-CONV-003-01", "AC-CONV-003-03", ["AC-CONV-003-02","搜索断网后显示一个错误及零行，重试恢复；后台子会话在搜索中显示未读，阅读后刷新仍已读"], ["AC-CONV-003-02","指定标题查询首次返回 500，重试恢复；跨标签读掉真实后台会话后刷新保留"],
  ],
  "p1-stop": [
    "AC-CONV-005-01", "AC-CONV-005-02",
  ],
  "p1-sync": [
    "AC-SYNC-002-01", "AC-SYNC-001-01", "AC-SYNC-003-01", "AC-SYNC-003-02",
    "AC-CONV-006-01", "AC-CONV-006-02", "AC-CONV-005-01", "AC-SYNC-001-02",
    "AC-SYNC-004-01", "AC-SYNC-004-02", "AC-SYNC-004-03", "AC-CONV-007-01",
  ],
  "p1-task-boundaries": [
    "AC-CONV-009-04",
  ],
  "p1-task-states": [
    "AC-CONV-009-05", "AC-CONV-009-06", "AC-CONV-009-09", "AC-CONV-009-12",
    "AC-TASK-001-01", "AC-CONV-008-05", ["AC-CONV-009-13","八节点包含四种状态，失败节点连接未开始节点的虚线可定位到下游任务"], ["AC-CONV-009-13","八节点依赖正常，二十一节点图首层4+1可见、轴向滚动、无重叠且能返回"],
  ],
  "p1-tasks-ui": [
    "AC-CONV-009-11", "AC-CONV-008-05", "AC-CONV-008-02", "AC-CONV-009-12",
  ],
  "p1-wire": [
    "AC-SYNC-001-01", "AC-SYNC-002-01", "AC-SYNC-001-02",
  ],
  "p1-wire-restart": [
    "AC-SYNC-001-02",
  ],
  "p10": [
    "AC-METRIC-001-01", "AC-METRIC-002-01", "AC-METRIC-003-01", "AC-METRIC-004-01",
    "AC-METRIC-005-01", "AC-METRIC-006-01", "AC-METRIC-002-02", "AC-METRIC-003-02",
    "AC-METRIC-001-02", "AC-METRIC-004-02", "AC-METRIC-005-02", "AC-METRIC-006-02",
  ],
  "p10-domain": [
    "TC-P10-E1", "TC-P10-SYSTEM-METRICS", "TC-P10-E2", "TC-P10-E3",
  ],
  "p2": [
    "AC-TASK-003-06", "AC-TASK-003-01", "AC-TASK-003-02", "AC-TASK-003-03",
    "AC-TASK-001-02", "AC-TASK-004-03", "AC-TASK-001-04", "AC-TASK-001-05",
  ],
  "p2-budget": [
    "AC-TASK-006-06", "AC-TASK-002-01", "AC-TASK-002-02",
  ],
  "p2-cancel-window": [
    "AC-TASK-006-01", ["AC-TASK-006-03","真实等候30秒，重载前后同一取消任务的消息、结束回执和公开交付物无增量"], ["AC-TASK-006-03","同次30秒窗口前后只读统计持久化消息和任务产物，增量均为零"], "AC-TASK-006-02",
  ],
  "p2-file": [
    "AC-TASK-003-03", "AC-CONV-009-16", "AC-CONV-009-17", "AC-TASK-003-05",
  ],
  "p2-lifecycle": [
    "AC-TASK-004-02", "AC-TASK-004-03", "AC-TASK-003-02", "AC-TASK-005-04",
    "AC-TASK-006-01", "AC-TASK-006-04",
  ],
  "p2-list": [
    "AC-TASK-001-04", "AC-TASK-001-01", "AC-TASK-001-02", "AC-TASK-001-03",
    "AC-TASK-001-06", "AC-TASK-001-05", ["AC-TASK-002-04","浏览器网络延迟两秒期间只显示加载提示，返回后再显示同一会话的任务"], ["AC-TASK-002-04","慢网实际任务列表读取延迟两秒，渲染加载时请求仍在途，响应后呈现刚才的任务"],
  ],
  "p2-recovery": [
    "AC-TASK-006-07",
  ],
  "p2-recovery-restart": [
    "AC-TASK-006-07", "AC-TASK-003-04", "AC-TASK-006-05",
  ],
  "p2-states": [
    "AC-TASK-002-01", "AC-TASK-002-02", "AC-TASK-001-03", "AC-TASK-002-03",
  ],
  "p2-token-budget": [
    "AC-TASK-006-06",
  ],
  "p2-ui": [
    ["AC-TASK-004-01","普通用户先完成 C2 工作，另一次 C3 在确认前不建子会话"], ["AC-TASK-004-02","C3真实等待一分钟仍未自动执行，用户确认后才创建子会话"], "AC-TASK-005-02", "AC-TASK-005-01",
    "AC-TASK-005-03", ["AC-TASK-004-01","通过五次浏览器对话触发 C0–C4，确认后核对每级实际任务和子会话归属"], "AC-TASK-004-04", ["AC-TASK-004-02","30分钟提醒与12小时概览只标记，等待方案仍可由用户拒绝"],
  ],
  "p3": [
    "AC-WORK-001-01", "AC-WORK-002-01", "AC-WORK-003-01", "AC-WORK-004-01",
    "AC-WORK-005-01", "AC-WORK-001-02", "AC-WORK-002-02", "AC-WORK-003-02",
    "AC-WORK-004-02", "AC-WORK-005-02",
  ],
  "p3-m20": [
    "M20-UI-STATE",
  ],
  "p3-more": [
    "AC-WORK-001-02", "AC-WORK-002-02", "AC-WORK-003-02", "AC-WORK-004-02",
    ["AC-WORK-005-02","当前会话视图列表零项，慢网、离线、拒绝访问与恢复后无重复和错误残留"], ["AC-WORK-005-02","自定义视图空库、加载、请求失败与权限拒绝可恢复，普通编辑器校验失败不写入，成功后只有一个版本"], "AC-WORK-002-01", "AC-WORK-003-01",
    "AC-WORK-004-01",
  ],
  "p4": [
    "AC-FILE-001-03", "AC-FILE-002-01", "AC-FILE-002-02", "AC-FILE-001-04",
    ["AC-FILE-001-01","文件标签可按会话聚合已上传的五个文件"], "AC-FILE-001-02", "AC-FILE-001-05", "AC-FILE-005-05",
    "AC-FILE-004-03", "AC-FILE-004-02", "AC-FILE-002-04", "AC-FILE-002-03",
    "AC-FILE-002-05", "AC-FILE-003-04", "AC-FILE-006-01", ["AC-FILE-001-01","同一会话列出两个生成产物和一个上传附件，页面同名逐条核对"],
    "AC-FILE-006-03", "AC-FILE-006-04", "AC-FILE-003-01", "AC-FILE-003-03",
    "AC-FILE-003-02", "AC-FILE-006-02", "P4-A3-A4",
  ],
  "p4-invalid-generation": [
    "AC-FILE-006-02",
  ],
  "p4-more": [
    "AC-FILE-003-04", "AC-FILE-004-01", "AC-FILE-004-02", "AC-FILE-004-04",
    "AC-FILE-005-01", "AC-FILE-002-01", "AC-FILE-002-02", "AC-FILE-002-03",
    "AC-FILE-002-04", "AC-FILE-002-05", "AC-FILE-005-04", "AC-FILE-004-06",
    "AC-FILE-001-05", "AC-FILE-001-06", "AC-FILE-003-05", "AC-FILE-001-02",
    "AC-FILE-001-01", "AC-FILE-003-03",
  ],
  "p4-paths": [
    "AC-FILE-005-02", "AC-FILE-005-03", "AC-FILE-004-05", "AC-FILE-005-05",
  ],
  "p5": [
    "AC-MEM-001-01", "AC-MEM-001-02", "AC-MEM-004-01", "AC-MEM-003-01",
    "AC-MEM-005-01", "AC-MEM-002-01", "AC-MEM-006-01", "AC-MEM-002-02",
    "AC-MEM-003-02", "AC-MEM-004-02", "AC-MEM-005-02", "AC-MEM-006-02",
  ],
  "p5-accessibility": [
    "TC-P5-E3",
  ],
  "p5-more": [
    "AC-MEM-001-02", "AC-MEM-002-02", "AC-MEM-003-02", "AC-MEM-004-02",
    "AC-MEM-005-02", "AC-MEM-006-02", "AC-MEM-004-01",
  ],
  "p5-upgrade": [
    "AC-MEM-006-01",
  ],
  "p5-upgrade-restart": [
    "AC-MEM-006-01",
  ],
  "p6": [
    "AC-TEAM-001-01", "AC-TEAM-001-02", "AC-TEAM-003-01", "AC-TEAM-004-01",
    "AC-TEAM-003-02", "AC-TEAM-006-02", "AC-TEAM-002-01", "AC-TEAM-005-01",
    "AC-TEAM-006-01", "AC-TEAM-005-02", "AC-TEAM-002-02", "AC-TEAM-004-02",
  ],
  "p7": [
    "AC-SCHED-001-01", "AC-SCHED-002-01", "AC-SCHED-003-01", "AC-SCHED-004-01",
    "AC-SCHED-004-02", "AC-SCHED-005-01", "AC-SCHED-001-02", "AC-SCHED-002-02",
    "AC-SCHED-003-02", "AC-SCHED-005-02",
  ],
  "p8": [
    "AC-SET-001-01", "AC-SET-001-02", "AC-SET-002-01", "AC-SET-002-02",
    "AC-SET-003-01", "AC-SET-003-02", "AC-SET-004-01", "AC-SET-004-02",
    "AC-SET-005-01", "AC-SET-005-02", "AC-SET-006-01", "AC-SET-006-02",
    "AC-SYS-001-01", "AC-SYS-001-02", "AC-SYS-002-01", "AC-SYS-002-02",
    "AC-SYS-003-01", "AC-SYS-003-02", "AC-SYS-004-01", "AC-SYS-004-02",
    "AC-SYS-005-01", "AC-SYS-005-02", "AC-SYS-006-01", "AC-SYS-006-02",
  ],
  "p8-about": [
    "AC-SET-005-02",
  ],
  "p8-backup-input": [
    "AC-SET-004-02",
  ],
  "p8-boundaries": [
    "AC-SYS-001-02", "AC-SYS-002-02", "AC-SYS-004-02", "AC-SYS-006-02",
  ],
  "p8-entry": [
    "AC-SET-005-01", "AC-SET-006-01",
  ],
  "p8-ops": [
    "AC-SYS-005-02", "AC-SYS-005-01", "AC-SYS-003-02", "AC-SET-002-02",
  ],
  "p9": [
    "AC-TOOL-001-01", "AC-TOOL-001-02", "AC-TOOL-002-01", "AC-TOOL-002-02",
    "AC-TOOL-003-01", "AC-TOOL-003-02", "AC-TOOL-005-01", "AC-TOOL-005-02",
    "AC-TOOL-004-01", "AC-TOOL-004-02", "AC-TOOL-006-01", "AC-TOOL-006-02",
    "AC-TOOL-007-01", "AC-TOOL-007-02",
  ],
  "p9-boundaries": [
    "AC-TOOL-002-02",
  ],
}

// Earlier frozen modules retain their original expected cases.
const historical = {
  "p1-resilience:b6303b5d39390f4b01014ec5fe4ffc8b7b58f571d4e52d3a3fdc9141b2e7ddc5": ["AC-CONV-001-02","AC-CONV-002-02","AC-CONV-005-02",["AC-CONV-008-01","本会话概览的目标、输入及任务和当前修订真实可见，与该会话正式投影的版本一致"],["AC-CONV-008-01","同会话中止回复后，未切走前的右栏与这次正式读取的当前修订相同"],"AC-CONV-008-04"],
  "p2-ui:b734afc82be70df4ce94ec59f39105b92f2536f8c3a3895d44420ae6f3a9b9ac": [["AC-TASK-004-01","普通用户先完成 C2 工作，另一次 C3 在确认前不建子会话"],"AC-TASK-004-02","AC-TASK-005-02","AC-TASK-005-01","AC-TASK-005-03",["AC-TASK-004-01","通过五次浏览器对话触发 C0–C4，确认后核对每级实际任务和子会话归属"],"AC-TASK-004-04"],
  "p3-more:008c4c7f945dc087f1e0ec1e14332e657a616a03ca24537c2fd6aa33f5ed92fc": ["AC-WORK-001-02","AC-WORK-002-02","AC-WORK-003-02","AC-WORK-004-02",["AC-WORK-005-02","当前会话视图列表零项，慢网、离线、拒绝访问与恢复后无重复和错误残留"],["AC-WORK-005-02","普通编辑器的非法问题选项得到具体反馈，更正、切会话与重试只保存一份"],"AC-WORK-002-01","AC-WORK-003-01","AC-WORK-004-01"],
}

// These additional test-plan cases are required on new module sources.
// Earlier recorded modules had a shorter plan. Pin their exact source before
// accepting a historical report without the extra case.
const domainAccessibility = {
  'p2-ui': {id:'TC-P2-E3', before:[
    'b734afc82be70df4ce94ec59f39105b92f2536f8c3a3895d44420ae6f3a9b9ac',
    'a8f7c80985c214ef9722186aae1746f2c7e97924f3346101fa39db1418741c3b',
    '44f1bfe45db9e7062dc21a9ee5073eaa834129f516579b6a0d8171638a2cc33c',
    '6bc9afc51602054ab9827e794fd760844e9093ee2981340cfeede43f0ce948ba',
  ]},
  p3: {id:'TC-P3-E3', before:[
    '1bb2822fecacc98069be4c77833cef1ac6f4ac86812bc58c7074ae88dd974a16',
    'ebc1def7cb8d850c77537da3d27323cb24fde9798f550b42a7ef925aaf5bb538',
  ]},
  p7: {id:'TC-P7-E3', before:['f9fe9678561dfb8ace853b434b4552b28b1e5344b6f7140d879e73ad839711be']},
  p8: {id:'TC-P8-E3', before:['f2c8ca5c6441da6d9b88d5624206db5ae9c20f49ce4f2c5420566316c4a315d9']},
  p9: {id:'TC-P9-E3', before:['6329644328e8dfba2fd873d6fa86e46d15a43b8640fbd774681954030766b5d3']},
}

export function expectedCases(name, moduleSHA, domain, options = {}) {
  if (name === 'probe') return ['entry-' + domain]
  const key = ({'p5-r1':'p5','p5-r2':'p5','p5-ranking':'p5-more'})[name] || name
  let cases = historical[key + ':' + moduleSHA] || current[key]
  if (key === 'p4' && options.model && options.model !== 'mock') {
    cases = cases.filter(entry => entry !== 'AC-FILE-006-02')
  }
  if (key === 'p1-tasks-ui' && options.groupPaging) {
    cases = cases.map(entry => entry === 'AC-CONV-008-05' ? [entry,'11个真实任务分组先3/11，浏览器断网补取不丢行，联网原组重试到11/11'] : entry)
    cases = [...cases,['AC-CONV-008-05','51项独立真实任务可按页浏览，保持会话和消息归属']]
  }
  if (key === 'p4-more' && options.legacyWorkspace) cases = [...cases,'AC-FILE-005-05']
  if (key === 'p5-more' && name !== 'p5-ranking' && !options.compareRecall) {
    cases = cases.filter(entry => entry !== 'AC-MEM-004-01')
  }
  const extra = domainAccessibility[key]
  if (extra && !extra.before.includes(moduleSHA)) cases = [...cases,extra.id]
  return cases
}
