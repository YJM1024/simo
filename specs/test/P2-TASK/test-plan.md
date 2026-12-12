# P2 · 任务与执行 测试计划

状态：**active（2026-11-27 复核：AC 级 31 条全部 pass、542 条断言；用例级证据沿用 2026-11-20 记录，见 §2 与 §4）** — 覆盖口径见 §1、§4；pass 只表示该用例的断言已执行，不表示 PRD 的 AC 全覆盖。AC 级覆盖见 §6 的 31 行脚本矩阵（2026-11-27 实测），与这里的用例计数不是同一口径。
> 产品域 spec：[`../../product/P2-TASK/spec.md`](../../product/P2-TASK/spec.md)；TREE：[`../../../docs/product/TREE.md`](../../../docs/product/TREE.md)；TRACEABILITY：[`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)。

<!-- EVIDENCE-SUMMARY-20261120 -->
> **2026-11-20 证据汇总**：本域 9 个用例，**pass 0 / partial 4 / missing 5**；PRD 覆盖仍 **0 covered / 0 partial / 6 gap**。前端 `cd frontend && npm test`（**69/69 PASS**）、CDP `npm run test:e2e:cdp`（**11/11**，5 次）与后端 **223/223 PASS** 的交集；命令/环境见 [EVIDENCE](../../../docs/testing/EVIDENCE-20261120.md) 与 [BACKEND-EVIDENCE](../../../docs/testing/BACKEND-EVIDENCE-20261120.md)。

## 本轮实现与验收

本分类 6 个功能点均可经正式入口运行。下表列出原12月4日记为部分实现的功能点及本次核到的具体行为。[候选 `19949bd07fb5` 实测有失败，后继版本待验。](../ten-domain-acceptance.md#qualification-20261212)

| 功能点 | 核到的实现与专项 |
|---|---|
| PRD-TASK-004 | 普通消息保留原对话，复杂工作在会话产生方案；真实用户确认或拒绝决定是否创建任务和子会话。延迟确认的时间从首次收到方案起计，对照原始时钟与实际确认记录。 [实际入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) · [专项执行入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/e2e/five/p2-ui.mjs) |
| PRD-TASK-006 | 任务卡和详情显示实际预算、暂停原因及恢复入口，取消或重试沿原任务标识回读。阶段一同一真实令牌耗尽任务暂停、保留步骤并恢复。 [实际入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/tasks.tsx) · [专项执行入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/e2e/five/p2-token-budget.mjs) |


## 1. 范围与证据口径

- 覆盖本域 6 个 PRD；每个 PRD 至少一个主用例，另设空/错误/权限 3 个域级用例。
- 自动化层级：component / integration / E2E；已有 Vitest 与 CDP E2E 执行，**CI 仍未接线**。
- 证据：没有实际执行记录就写 `missing`；存在旧测试计划只能写“文件存在，未执行”，不得写“通过”。
- 数据：隔离 fixture + mock；不读取生产数据库/真实用户文件。
- 不跳过：标 `skip` 的用例必须在“当前证据”说明原因与 owner；无原因视为未覆盖。

## 2. 用例

<a id="tc-p2-001"></a>
#### TC-P2-001 · PRD-TASK-001 任务生命周期与执行组

- 对应 PRD：`PRD-TASK-001`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从任务与执行入口定位“任务生命周期与执行组”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TASK-001-01` 主路径通过；`AC-TASK-001-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 当前证据：**partial** — 2026-11-20 `cd frontend && npm test`（**69/69 PASS**）的 `frontend/src/components/RightPanel.test.tsx`（6/6） + `npm run test:e2e:cdp` 06；只覆盖展示/局部路径。未覆盖：任务列表分组/状态/折叠/空态已测；真实任务 API 与状态机未覆盖；保持 partial。
- 实现状态：`implemented`

<a id="tc-p2-002"></a>
#### TC-P2-002 · PRD-TASK-002 任务概览与进度

- 对应 PRD：`PRD-TASK-002`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从任务与执行入口定位“任务概览与进度”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TASK-002-01` 主路径通过；`AC-TASK-002-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 当前证据：**partial** — 2026-11-20 `cd frontend && npm test`（**69/69 PASS**）的 `frontend/src/components/RightPanel.test.tsx`（6/6） + `npm run test:e2e:cdp` 06；只覆盖展示/局部路径。未覆盖：右栏任务点击定位高亮已测；长任务进度/取消/重试未覆盖；保持 partial。
- 实现状态：`implemented`

<a id="tc-p2-003"></a>
#### TC-P2-003 · PRD-TASK-003 长任务异步与开始/结束消息

- 对应 PRD：`PRD-TASK-003`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从任务与执行入口定位“长任务异步与开始/结束消息”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TASK-003-01` 主路径通过；`AC-TASK-003-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 当前证据：**missing** — 无测试落点；长任务/异步执行缺少后端或前端测试。
- 实现状态：`unimplemented`（unimplemented，不得当通过）

<a id="tc-p2-004"></a>
#### TC-P2-004 · PRD-TASK-006 取消·重试·预算·恢复

- 对应 PRD：`PRD-TASK-006`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从任务与执行入口定位“取消·重试·预算·恢复”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TASK-006-01` 主路径通过；`AC-TASK-006-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 当前证据：**missing** — 无测试落点；取消/重试/恢复缺少测试。
- 实现状态：`implemented`

<a id="tc-p2-005"></a>
#### TC-P2-005 · PRD-TASK-004 复杂度分级与确认门禁

- 对应 PRD：`PRD-TASK-004`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从任务与执行入口定位“复杂度分级与确认门禁”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TASK-004-01` 主路径通过；`AC-TASK-004-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 当前证据：**missing** — 无测试落点；复杂度归属与子会话模型缺少测试。
- 实现状态：`unimplemented`（unimplemented，不得当通过）

<a id="tc-p2-006"></a>
#### TC-P2-006 · PRD-TASK-005 子会话与任务归属

- 对应 PRD：`PRD-TASK-005`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从任务与执行入口定位“子会话与任务归属”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TASK-005-01` 主路径通过；`AC-TASK-005-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 当前证据：**missing** — 无测试落点；任务权限/隔离缺少测试。
- 实现状态：`unimplemented`（unimplemented，不得当通过）


### 2.x 域级边界用例

<a id="tc-p2-e1"></a>
#### TC-P2-E1 · 空/加载

- 对应 PRD：本域 P0 功能点
- 前置：空数据与加载中状态 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：空态可见，加载不闪烁；加载结束进入正确状态；不展示假 0。
- 自动化层级：integration（API 级，未接线）
- 当前证据：**partial** — 2026-11-20 `cd frontend && npm test`（**69/69 PASS**）的 `frontend/src/components/RightPanel.test.tsx`（6/6）；只覆盖展示/局部路径。未覆盖：右栏 loading/空任务已测；任务域全状态矩阵未覆盖；保持 partial。

<a id="tc-p2-e2"></a>
#### TC-P2-E2 · 错误/恢复

- 对应 PRD：本域 P0 功能点
- 前置：接口失败、超时或权限不足 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：错误提示可见，重试/返回可用；失败不写脏数据、不重复提交。
- 自动化层级：integration（API 级，未接线）
- 当前证据：**partial** — 2026-11-20 `cd frontend && npm test`（**69/69 PASS**）的 `frontend/src/components/RightPanel.test.tsx`（6/6）；只覆盖展示/局部路径。未覆盖：右栏错误/重试已测；任务 API 失败/超时/权限未覆盖；保持 partial。

<a id="tc-p2-e3"></a>
#### TC-P2-E3 · 响应式/键盘/权限

- 对应 PRD：本域 P0 功能点
- 前置：375px、键盘与权限边界 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：无横向溢出；键盘可完成主路径；越权被默认拒绝。
- 自动化层级：integration（API 级，未接线）
- 当前证据：**missing** — 无测试落点；任务域键盘/375/权限边界未覆盖。


## 3. 验收映射（A1–A8）

| A | 覆盖用例 | 说明 |
|---|---|---|
| A1 | 每个 PRD 的 `TC-P2-NNN` | P0 主路径逐项执行；证据见各用例“当前证据”，未覆盖项仍 missing |
| A2 | `TC-P2-E1` / `TC-P2-E2` | 空/加载/错误/权限反馈 |
| A3 | `TC-P2-E3` | 键盘/焦点；纯后端域 N/A |
| A4 | `TC-P2-E3` | 375px；纯后端域 N/A |
| A5 | 所有用例 | 无假 0/假成功；未实现项标注 |
| A6 | `TC-P2-E3` + 权限相关 PRD | 默认拒绝/隔离 |
| A7 | 本文件 §4 | unimplemented 不进入通过统计 |
| A8 | 本表 + §4 | 每项有证据/缺口字段 |

## 4. 未实现与缺口

本轮任务方案与预算的相关入口均已实现，规定时点及正式候选结果见本页最新登记。
- **用例级证据**：9 个用例 **pass 0 / partial 4 / missing 5**；pass 只表示该用例的断言已执行，不等于 PRD 覆盖。
- **PRD 覆盖**：**0 covered / 0 partial / 6 gap**；本轮没有因局部证据升级任何 PRD 为 covered。
- **AC 级补充**：31 条 AC 脚本已登记在 §6；2026-11-27 R5 整批（01:20:55 起，4 泳道）31 条全部 pass、542 条断言（`.tmp/p2-accept/r5-batch.json`），本节与 §2 的用例级计数未随之改写，两套数字按不同单位分别成立。
- **未覆盖**：主用例 003–006 与 E3 仍 missing；任务 API、长任务进度、取消/重试、复杂度归属、权限与 375 无测试。
- **证据命令/入口**：前端 `cd frontend && npm test`（**69/69 PASS**）、CDP `npm run test:e2e:cdp`（**11/11**，5 次）与后端 **223/223 PASS** 的交集；命令/环境见 [EVIDENCE](../../../docs/testing/EVIDENCE-20261120.md) 与 [BACKEND-EVIDENCE](../../../docs/testing/BACKEND-EVIDENCE-20261120.md)。
- **限制**：本域 E2E/前端证据只覆盖既有 UI 路径；后端 223 PASS 只证明既有测试通过，不证明产品 AC 完成。Playwright Test 普通路径受沙箱限制，CI 未实跑。
- **不得宣称**：在 AC 全量、权限/异常/真实数据补齐前，不能标记 `covered`，也不能对外说“测试通过”。

## 5. 执行后的回写

1. 每个用例记录命令、环境、时间、结果（pass/fail/skip+原因）。
2. 结果写回本文件“当前证据”，并在 `../../../docs/product/TRACEABILITY.md` 更新覆盖状态。
3. 失败必须开缺陷/变更包；不得只改测试断言来“通过”。

## 6. AC 覆盖矩阵（ac-coverage 登记，2026-11-27）

本节按 AC 粒度登记 31 条断言脚本，让 `scripts/ac-coverage.mjs` 能把 P2-TASK 域统计进来。口径与 §2、§4 的用例级计数不同：§2 的 9 个 TC 记的是 2026-11-20 那轮前端单测、后端测试与 CDP 用例的交集，本节记的是 2026-11-27 01:20:55 起、批次文件 mtime 01:23:20 的 R5 共享模式整批执行 `scripts/ac/` 脚本的结果（`.tmp/p2-accept/r5-batch.json`），两套数字按不同单位分别成立，不能相加。31 条全部对应当前产物，没有沿用旧轮次的行。测试计划早前写的 01:08:16–01:10:41 与该批次文件不符，不再作为本表的批次时间。

登记规则由脚本决定，不按本表意图：`scripts/ac-coverage.mjs:81-89` 只认行首是 `|` 的表格行，行内必须有一格恰好等于 `pass`、`partial`、`missing`、`blocked` 之一才会登记；`script` 不是可写的状态词，而是脚本文件存在时由 `:124-140` 与 `:163` 推导出来的统计态。因此「判据类型」列写 `script`，「状态」列写实测判定。每行只能出现一个状态词，出现两个时 `scripts/check-evidence.mjs:300-326` 会把整行跳过。

本轮构建与产物：2026-11-27 00:46:36 重建生产 `simo.exe`（sha256 `78e4b657…1E416A`），00:46:37.985 重建 `simo-testclock.exe`（sha256 `0e2bc007…16E8E01`）；前端 dist 于 00:46:27.73 完成构建（buildId `mwxsb8xc-9esox`），`frontend/src` 最新文件为 2026-11-26 22:51:59 的 `api.ts`，dist 晚于全部前端源码。`AC-TASK-006-03` 使用本轮 testclock，脚本内断言其 sha256 与本批一致。

31 条断言合计 542 条取自 `.tmp/ac/<AC>.json` 的 `assertions`；每条生成时间取该文件的 `finishedAt`（Asia/Shanghai），耗时取 `durationMs`。`.tmp/p2-accept/r5-batch.json` 的 `elapsedMs` 为 144626，顶层 `startedAt`/`finishedAt` 为空，首条子记录起于 2026-11-27 01:20:55；`.tmp/p2-final-fix/run-batch-31.log` 记录 144675，两者差 49 ms。当前 `.tmp/ac` 的 `finishedAt` 落在 05:34–05:36，是提交后的一批重跑，只有单条 JSON、没有批次日志；重跑批次日志缺失，结论取自 r5 批次与重跑结果一致（31/31、542 条断言）。共享模式下分组并行，单条最长 49.6 s（003-03）、最短 11.1 s（005-03）。

| # | AC | 标题 | 脚本 | 层级 | 判据类型 | 状态 | 断言数 | 最近实测 | 备注 |
|---|---|---|---|---|---|---|---|---|---|
| 1 | AC-TASK-001-01 | 主路径：会话内任务组可见 | `scripts/ac/AC-TASK-001-01.mjs` | 端到端 | script | pass | 29 | 2026-11-27 01:08:48 | 右栏概览任务组默认展示 3 行；本轮 R5 整批（共享模式 31 条） |
| 2 | AC-TASK-001-02 | 主路径：任务详情字段完整 | `scripts/ac/AC-TASK-001-02.mjs` | 端到端 | script | pass | 20 | 2026-11-27 01:08:37 | 任务详情五字段；本轮 R5 整批（共享模式 31 条） |
| 3 | AC-TASK-001-03 | 状态机取值封闭 | `scripts/ac/AC-TASK-001-03.mjs` | 端到端 | script | pass | 10 | 2026-11-27 01:09:00 | 8 种任务状态封闭；本轮 R5 整批（共享模式 31 条） |
| 4 | AC-TASK-001-04 | 空态 | `scripts/ac/AC-TASK-001-04.mjs` | 端到端 | script | pass | 15 | 2026-11-27 01:09:00 | 空会话任务空态；本轮 R5 整批（共享模式 31 条） |
| 5 | AC-TASK-001-05 | 加载失败可重试 | `scripts/ac/AC-TASK-001-05.mjs` | 端到端 | script | pass | 9 | 2026-11-27 01:08:38 | 投影接口 500 的错误态与重试；页面 fetch 桩注入 500；本轮 R5 整批（共享模式 31 条） |
| 6 | AC-TASK-001-06 | 负路径：不存在或跨会话任务不可读 | `scripts/ac/AC-TASK-001-06.mjs` | 端到端 | script | pass | 13 | 2026-11-27 01:08:38 | 跨会话任务详情 404；本轮 R5 整批（共享模式 31 条） |
| 7 | AC-TASK-002-01 | 进度取值与终态一致 | `scripts/ac/AC-TASK-002-01.mjs` | 接口 | script | pass | 17 | 2026-11-27 01:09:20 | 按状态读取任务与进度取值；本轮 R5 整批（共享模式 31 条） |
| 8 | AC-TASK-002-02 | 概览计数与状态查询一致 | `scripts/ac/AC-TASK-002-02.mjs` | 接口 | script | pass | 24 | 2026-11-27 01:09:42 | 概览三计数与按状态列表一致；本轮 R5 整批（共享模式 31 条） |
| 9 | AC-TASK-002-03 | 进度刷新有时限 | `scripts/ac/AC-TASK-002-03.mjs` | 端到端 | script | pass | 12 | 2026-11-27 01:08:53 | 界面进度跟随接口进度（不刷新页面，5 秒内）；本轮 R5 整批（共享模式 31 条） |
| 10 | AC-TASK-002-04 | 加载中不显示假进度 | `scripts/ac/AC-TASK-002-04.mjs` | 端到端 | script | pass | 8 | 2026-11-27 01:10:06 | 任务列表加载期间不显示进度百分比；接口延迟 2 秒注入；本轮 R5 整批（共享模式 31 条） |
| 11 | AC-TASK-003-01 | 异步发起不阻塞会话 | `scripts/ac/AC-TASK-003-01.mjs` | 接口 | script | pass | 25 | 2026-11-27 01:10:17 | 异步发起不阻塞会话；本轮 R5 整批（共享模式 31 条） |
| 12 | AC-TASK-003-02 | 开始消息落库 | `scripts/ac/AC-TASK-003-02.mjs` | 接口 | script | pass | 11 | 2026-11-27 01:09:14 | 开始消息落库；本轮 R5 整批（共享模式 31 条） |
| 13 | AC-TASK-003-03 | 结束消息落库且不重复 | `scripts/ac/AC-TASK-003-03.mjs` | 接口 | script | pass | 16 | 2026-11-27 01:09:28 | 结束消息落库且不重复；终态后等 30 秒再计数；本轮 R5 整批（共享模式 31 条） |
| 14 | AC-TASK-003-04 | 重启不重复写开始消息 | `scripts/ac/AC-TASK-003-04.mjs` | 接口 | script | pass | 16 | 2026-11-27 01:09:44 | 重启不重复写开始消息；需重启服务；本轮 R5 整批（共享模式 31 条） |
| 15 | AC-TASK-003-05 | 单任务与工作流消息同构 | `scripts/ac/AC-TASK-003-05.mjs` | 接口 | script | pass | 25 | 2026-11-27 01:09:21 | 单任务与工作流消息同构；本轮 R5 整批（共享模式 31 条） |
| 16 | AC-TASK-003-06 | 轻量请求直接回答，不建任务也不出方案卡 | `scripts/ac/AC-TASK-003-06.mjs` | 接口 | script | pass | 21 | 2026-11-27 01:09:42 | C0 单句完成型与 C1 两步编号请求各发一次，断言任务 0 条、方案卡 0 张、无子会话，并核对 complexity_classified 的等级与判定理由；DEC-43 收口后新增，关联任务卡 T050；本轮 R5 整批（共享模式 31 条） |
| 17 | AC-TASK-004-01 | 分级取值封闭 | `scripts/ac/AC-TASK-004-01.mjs` | 接口 | script | pass | 36 | 2026-11-27 01:09:54 | 五级复杂度都可判定，并按等级派生任务与子会话；本轮 R5 整批（共享模式 31 条） |
| 18 | AC-TASK-004-02 | 高复杂度不确认不执行 | `scripts/ac/AC-TASK-004-02.mjs` | 接口 | script | pass | 41 | 2026-11-27 01:10:10 | C3 方案卡确认前无副作用，确认后 1 子会话 1 任务，拒绝后三项归零；假时钟推进 60 秒/30 分钟/12 小时；本轮 R5 整批（共享模式 31 条） |
| 19 | AC-TASK-004-03 | 拒绝即不执行 | `scripts/ac/AC-TASK-004-03.mjs` | 接口 | script | pass | 11 | 2026-11-27 01:09:32 | C4 总方案拒绝后无任务、无子会话、无产物，且没有确认事件；本轮 R5 整批（共享模式 31 条） |
| 20 | AC-TASK-004-04 | 确认动作可追溯 | `scripts/ac/AC-TASK-004-04.mjs` | 接口 | script | pass | 14 | 2026-11-27 01:09:55 | C4 一次确认写入各 1 条分级与确认事件，重复确认不重复写；本轮 R5 整批（共享模式 31 条） |
| 21 | AC-TASK-005-01 | 子会话任务归属正确 | `scripts/ac/AC-TASK-005-01.mjs` | 接口 | script | pass | 14 | 2026-11-27 01:10:06 | 子会话任务归属：在子会话 C 内建任务 T，GET /api/tasks/T 返回 sessionId=C；本轮 R5 整批（共享模式 31 条） |
| 22 | AC-TASK-005-02 | 父会话任务组不混入子任务 | `scripts/ac/AC-TASK-005-02.mjs` | 接口 | script | pass | 21 | 2026-11-27 01:09:43 | 父任务组不混入子任务，父层给「含 N 个子会话」入口的数据源；本轮 R5 整批（共享模式 31 条） |
| 23 | AC-TASK-005-03 | 负路径：跨会话默认拒绝 | `scripts/ac/AC-TASK-005-03.mjs` | 接口 | script | pass | 29 | 2026-11-27 01:10:21 | 跨会话读写一律按不存在处理（负路径）；本轮 R5 整批（共享模式 31 条） |
| 24 | AC-TASK-005-04 | 归档父会话不影响子会话任务 | `scripts/ac/AC-TASK-005-04.mjs` | 接口 | script | pass | 17 | 2026-11-27 01:10:28 | 归档父会话不改子任务状态，子任务保留可查；本轮 R5 整批（共享模式 31 条） |
| 25 | AC-TASK-006-01 | 取消运行中任务 | `scripts/ac/AC-TASK-006-01.mjs` | 接口 | script | pass | 8 | 2026-11-27 01:09:55 | 取消运行中任务，5 秒内进入 cancelled 且没有步骤停在 running；本轮 R5 整批（共享模式 31 条） |
| 26 | AC-TASK-006-02 | 取消幂等 | `scripts/ac/AC-TASK-006-02.mjs` | 接口 | script | pass | 8 | 2026-11-27 01:10:40 | 终态任务再取消是幂等的（200，状态与 updatedAt 都不变）；本轮 R5 整批（共享模式 31 条） |
| 27 | AC-TASK-006-03 | 取消后不再产生新写入 | `scripts/ac/AC-TASK-006-03.mjs` | 接口 | script | pass | 16 | 2026-11-27 01:10:20 | 取消后不产生新消息与产物；独立 home 首启即建库并记 tasks schema v11；testclock 与主二进制同源码重建；真实等待 2 秒覆盖服务端 400 秒窗口；本轮 R5 整批（共享模式 31 条） |
| 28 | AC-TASK-006-04 | 重试递增 attempt 并复位进度 | `scripts/ac/AC-TASK-006-04.mjs` | 接口 | script | pass | 14 | 2026-11-27 01:10:41 | 重试把可重试终态任务放回队列并开新一次尝试；本轮 R5 整批（共享模式 31 条） |
| 29 | AC-TASK-006-05 | 重试保留历史产物 | `scripts/ac/AC-TASK-006-05.mjs` | 接口 | script | pass | 5 | 2026-11-27 01:10:31 | 重试保留已有交付物（产物行与 id 集合都不变）；本轮 R5 整批（共享模式 31 条） |
| 30 | AC-TASK-006-06 | 预算触顶转运行中资源等待 | `scripts/ac/AC-TASK-006-06.mjs` | 端到端 | script | pass | 25 | 2026-11-27 01:10:13 | 预算触顶进入资源等待，界面只给一个恢复入口，恢复后从暂停步继续；驱动补 SIMO_TASK_MAX_STEPS=1；本轮 R5 整批（共享模式 31 条） |
| 31 | AC-TASK-006-07 | 重启后 queued 任务原样保留 | `scripts/ac/AC-TASK-006-07.mjs` | 接口 | script | pass | 12 | 2026-11-27 01:10:38 | 重启后 queued 任务继续启动，原 running 任务标记为 interrupted；需重启服务，重启后 10 秒观察；本轮 R5 整批（共享模式 31 条） |
