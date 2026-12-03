# P6 · 团队与智能体 测试计划

状态：**已验收（2026-12-04；12/12 AC full）** — 每项 AC 均有独立真实浏览器场景与截图；Go / 前端单测和集成证据另列。
> 产品域 spec：[`../../product/P6-TEAM/spec.md`](../../product/P6-TEAM/spec.md)；TREE：[`../../../docs/product/TREE.md`](../../../docs/product/TREE.md)；TRACEABILITY：[`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)。

> **2026-12-04 验收证据**：精确候选 `7900ecf` 的真实 Chrome 158 报告 12/12 `full`、28 张截图，结果已录入[十域验收记录](../ten-domain-acceptance.md)。关键路径包含两次独立非主会话建队及模板角色重载、真实对话创建及投影、触发器失败重试和实际交接、成员/外部读写隔离、两个成员任务并行终态和真实取消/权限拒绝，以及空态、离线恢复、375px 和键盘焦点。可按下方 runner 命令重跑 P6。
>
> **自动化回归**：后端 `TestIntegrationP6TeamRosterMembersIsolationTriggersAndBoardReload`、`TestIntegrationP6TeamTasksExecuteInParallelPersistProgressAndCancelByMemberScope`、`TestIntegrationP6TeamBatchPersistsReplaysAndScopesMemberTasks`、`TestIntegrationP6TeamBatchTransactionFailuresRollBack`、`TestIntegrationP6TeamBatchRejectsInvalidAssignmentsWithoutSideEffects` 及 `TestUnitP6TeamDispatchRejectsMissingScopeAndReturnsStorageErrors`；前端 `TeamHub.test.tsx`、`TeamHub.integration.test.tsx`。浏览器候选由独立 QA 构建，不把 fixture-only 测试计入用户流程。

## 1. 范围与证据口径

- 覆盖本域 6 个 PRD；每个 PRD 至少一个主用例，另设空/错误/权限 3 个域级用例。
- 自动化层级：component / integration / E2E；当前仅登记目标层级，**尚未接线到 CI**。
- 证据：没有实际执行记录就写 `missing`；存在旧测试计划只能写“文件存在，未执行”，不得写“通过”。
- 数据：隔离 fixture + mock；不读取生产数据库/真实用户文件。
- 不跳过：标 `skip` 的用例必须在“当前证据”说明原因与 owner；无原因视为未覆盖。

## 2. 用例

<a id="tc-p6-001"></a>
#### TC-P6-001 · PRD-TEAM-001 智能体 roster 与模型

- 对应 PRD：`PRD-TEAM-001`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从团队与智能体入口定位“智能体 roster 与模型”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TEAM-001-01` 主路径通过；`AC-TEAM-001-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：component / HTTP integration / real-browser E2E
- 当前证据：**pass** — `TeamHub.test.tsx` 覆盖真实 roster、空态、加载失败和重试；浏览器 `AC-TEAM-001-01/02` 在精确候选 `7900ecf` full，通过真实 roster/model 读取、注入请求失败并恢复，截图 `p6-001` 至 `p6-003`。报告见本节顶部链接。
- 实现状态：`implemented`

<a id="tc-p6-002"></a>
#### TC-P6-002 · PRD-TEAM-002 团队成员=子会话+负责人

- 对应 PRD：`PRD-TEAM-002`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从团队与智能体入口定位“团队成员=子会话+负责人”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TEAM-002-01` 主路径通过；`AC-TEAM-002-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：unit / integration / real-browser E2E
- 当前证据：**pass** — `TestIntegrationP6TeamRosterMembersIsolationTriggersAndBoardReload`、`TestIntegrationI95TeamTemplateInheritanceAndOwnerRoundTrip` 覆盖负责人、成员子会话和重载；浏览器 `AC-TEAM-002-01/02` full，使用两次新建独立会话，核实 canonical agent IDs、不同子会话 ID、持久投影和主会话空隔离。
- 实现状态：`implemented`

<a id="tc-p6-003"></a>
#### TC-P6-003 · PRD-TEAM-005 团队内部消息隔离

- 对应 PRD：`PRD-TEAM-005`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从团队与智能体入口定位“团队内部消息隔离”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TEAM-005-01` 主路径通过；`AC-TEAM-005-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：unit / integration / real-browser E2E
- 当前证据：**pass** — `TestUnitSol95TeamMessageChecksMembershipAndBroadcastsOnlyOnce`、`TestIntegrationI95TeamDeliveryRechecksTargetAndClaimAtAdmission` 和 `TestIntegrationI95TeamDeliveryArchiveRefusalRecoveryAndPublicReadbacks` 覆盖成员授权、持久投递、拒绝和恢复；浏览器 `AC-TEAM-005-01/02` full，成员子会话读取成功，main/外部读写拒绝，刷新后只保留一条真实消息。
- 实现状态：`implemented`

<a id="tc-p6-004"></a>
#### TC-P6-004 · PRD-TEAM-003 团队模板·角色·触发器

- 对应 PRD：`PRD-TEAM-003`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从团队与智能体入口定位“团队模板·角色·触发器”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TEAM-003-01` 主路径通过；`AC-TEAM-003-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：component / HTTP integration / real-browser E2E
- 当前证据：**pass** — `TeamHub.test.tsx`、`TeamHub.integration.test.tsx` 覆盖角色模板写入/应用和触发器请求；`TestIntegrationP6TeamRosterMembersIsolationTriggersAndBoardReload`、`TestIntegrationFixTeamTriggerConcurrentDeliveryCommitsOneTargetTurn` 覆盖持久化和并发幂等；浏览器 `AC-TEAM-003-01/02` full，包含两种成员选择、刷新重载、故障重试及真实 fired 状态。
- 实现状态：`implemented`

<a id="tc-p6-005"></a>
#### TC-P6-005 · PRD-TEAM-004 团队只读投影与对话创建

- 对应 PRD：`PRD-TEAM-004`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从团队与智能体入口定位“团队只读投影与对话创建”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TEAM-004-01` 主路径通过；`AC-TEAM-004-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：HTTP integration / real-browser E2E
- 当前证据：**pass** — `TestIntegrationP6TeamRosterMembersIsolationTriggersAndBoardReload` 验证持久团队投影；浏览器 `AC-TEAM-004-01/02` full，真实对话 POST 回执绑定精确新会话，读取已保存投影，并验证 offline 错误恢复、375px 无横溢和键盘焦点。
- 实现状态：`implemented`

<a id="tc-p6-006"></a>
#### TC-P6-006 · PRD-TEAM-006 子代理并行与团队任务板

- 对应 PRD：`PRD-TEAM-006`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从团队与智能体入口定位“子代理并行与团队任务板”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TEAM-006-01` 主路径通过；`AC-TEAM-006-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：unit / integration / real-browser E2E
- 当前证据：**pass** — `TestIntegrationP6TeamTasksExecuteInParallelPersistProgressAndCancelByMemberScope` 证明两个不同成员任务可并发进入执行并持久进度，验证取消和成员范围；`TestIntegrationP6TeamBatchPersistsReplaysAndScopesMemberTasks`、回滚/非法分派测试覆盖幂等与失败一致性；浏览器 `AC-TEAM-006-01/02` full，两个任务真实到达终态，权限拒绝可见并能重试真实取消。
- 实现状态：`implemented`


### 2.x 域级边界用例

<a id="tc-p6-e1"></a>
#### TC-P6-E1 · 空/加载

- 对应 PRD：本域 P0 功能点
- 前置：空数据与加载中状态 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：空态可见，加载不闪烁；加载结束进入正确状态；不展示假 0。
- 自动化层级：unit + real-browser E2E
- 当前证据：**pass** — `TeamHub.test.tsx` 验证空 roster/空团队；浏览器 `AC-TEAM-006-02` 验证真实空任务板无虚构行，`AC-TEAM-002-02` 验证 main 返回空成员隔离投影。

<a id="tc-p6-e2"></a>
#### TC-P6-E2 · 错误/恢复

- 对应 PRD：本域 P0 功能点
- 前置：接口失败、超时或权限不足 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：错误提示可见，重试/返回可用；失败不写脏数据、不重复提交。
- 自动化层级：component / real-browser E2E
- 当前证据：**pass** — 浏览器注入 roster、团队板、消息、触发器写入及触发投递错误，验证可见错误/重试；`AC-TEAM-006-02` 另核验取消权限拒绝后真实取消恢复。截图列在候选报告中。

<a id="tc-p6-e3"></a>
#### TC-P6-E3 · 响应式/键盘/权限

- 对应 PRD：本域 P0 功能点
- 前置：375px、键盘与权限边界 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：无横向溢出；键盘可完成主路径；越权被默认拒绝。
- 自动化层级：component / real-browser E2E
- 当前证据：**pass** — 浏览器 `AC-TEAM-004-02` 证明 375px 无横向溢出、键盘焦点可见；`AC-TEAM-002-02`、`AC-TEAM-005-01/02` 与 `AC-TEAM-006-02` 覆盖外部投影/消息/取消拒绝。


## 3. 验收映射（A1–A8）

| A | 覆盖用例 | 说明 |
|---|---|---|
| A1 | 每个 PRD 的 `TC-P6-NNN` | P0 主路径逐项执行；证据见各用例“当前证据” |
| A2 | `TC-P6-E1` / `TC-P6-E2` | 空/加载/错误/权限反馈 |
| A3 | `TC-P6-E3` | 键盘/焦点；纯后端域 N/A |
| A4 | `TC-P6-E3` | 375px；纯后端域 N/A |
| A5 | 所有用例 | 无假 0/假成功；未实现项标注 |
| A6 | `TC-P6-E3` + 权限相关 PRD | 默认拒绝/隔离 |
| A7 | 本文件 §4 | unimplemented 不进入通过统计 |
| A8 | 本表 + §4 | 每项有证据/缺口字段 |

## 4. 未实现与缺口

- **unimplemented**：无。
- **用例级证据**：9 个用例 **pass 9 / partial 0 / missing 0**；12 条 AC 真实浏览器 12/12 full。
- **PRD 覆盖**：**6 covered / 0 partial / 0 gap**。
- **未覆盖**：无本 spec 所列 AC 缺口；完整性以本页关联报告和所列自动化用例为准。
- **证据命令/入口**：`cd backend && GOCACHE=/tmp/simo-p6-gocache go test ./internal/modules/chat -run '^(TestIntegrationP6Team|TestUnitP6TeamDispatch|TestIntegrationI95Team|TestIntegrationFixTeamTrigger)' -count=1`；任务服务与批量分派测试见各 PRD 条目。前端 `npm test -- --run src/components/TeamHub.test.tsx src/components/TeamHub.integration.test.tsx`、`npm run typecheck`。浏览器重跑：`node frontend/e2e/five/build.mjs <out>/build`，随后 `node frontend/e2e/five/isolated.mjs <out>/build/build.json <out>/browser 43010 p6`；结果归档到[十域验收记录](../ten-domain-acceptance.md)。
- **限制**：Chrome UI 流程使用 mock 模型；团队持久化、成员权限、触发投递和并行任务通过真实后端/SQLite 集成路径验证。Windows 与 Linux 独立运行结果由统一验收记录汇总；本页只列出实际通过的案例，不把单平台输出视为跨平台签收。

## 5. 执行后的回写

1. 每个用例记录命令、环境、时间、结果（pass/fail/skip+原因）。
2. 结果写回本文件“当前证据”，并在 `../../../docs/product/TRACEABILITY.md` 更新覆盖状态。
3. 失败必须开缺陷/变更包；不得只改测试断言来“通过”。
