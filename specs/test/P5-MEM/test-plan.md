# P5 · 记忆 测试计划

状态：**active（v11 双平台复核；用例级旧基线保留，MEM-006 已有 2/2 AC 完整验收）** — 覆盖口径见 §1、§4；pass 只表示该用例的断言已执行，不表示 PRD 的 AC 全覆盖。
> 产品域 spec：[`../../product/P5-MEM/spec.md`](../../product/P5-MEM/spec.md)；TREE：[`../../../docs/product/TREE.md`](../../../docs/product/TREE.md)；TRACEABILITY：[`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)。

<!-- EVIDENCE-SUMMARY-20261120 -->
> **2026-11-20 证据汇总**：本域 9 个用例，**pass 4 / partial 1 / missing 4**；PRD 覆盖仍 **0 covered / 5 partial / 1 gap**。后端 `cd backend && go test ./... -count=1 -json`（**223/223 PASS**，exit 0；日志 `.tmp/backend-fulltest-20261120.jsonl`）；前端证据不适用于本域或未覆盖本域。
>
> **2026-11-21 补充**：新增 `TestP5MemoryEmptyAndUnknownContract`（`backend/cmd/simo/contract_edges_test.go`），覆盖空库列表/V3 列表、非法 `limit` 回退、未知条目 404 统一 JSON、空 scopes；E1、E2 由 missing 升为 partial。该测试只证明 API 边界，不证明前端空/错误态，不升级 PRD covered。

## 本轮实现与验收

本分类 6 个功能点均可经正式入口运行。下表列出原12月4日记为部分实现的功能点及本次核到的具体行为。[候选 `19949bd07fb5` 实测有失败，后继版本待验。](../ten-domain-acceptance.md#qualification-20261212)

| 功能点 | 核到的实现与专项 |
|---|---|
| PRD-MEM-001 | 记忆条目页支持搜索、详情及作用域；501条更新的无关记录之后，旧授权条目仍应经原查询读取。主键详情与可见性先于分页两个入口分别有专项。 [实际入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/memory/MemoryEntry.tsx) · [专项执行入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/e2e/five/p5.mjs) |
| PRD-MEM-002 | 实体与关系页读取对应关系和金字塔；模型读发布摘要时按每个真实来源与版本核定会话权限。开发Q比较同一项目的两会话、操作员、来源故障及恢复。 [实际入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/memory/MemoryEntry.tsx) · [专项执行入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/e2e/five/p5-more.mjs) |
| PRD-MEM-003 | 争议页保留同一事项的两个版本和来源，显示实际争议状态及恢复结果。争议读取与记忆子域权限分别核对。 [实际入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/memory/MemoryEntry.tsx) · [专项执行入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/e2e/five/p5-more.mjs) |
| PRD-MEM-004 | 召回页运行R1或R2，展示实际排序、引用与异常恢复，保留两种模式的观察结果。按已知样本验证排序、引用与作用域。 [实际入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/memory/MemoryOperations.tsx) · [专项执行入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/e2e/five/p5-more.mjs) |
| PRD-MEM-005 | 维护页可查看向量召回开关、触发巩固并回读状态及回执，错误反馈可以重试。向量与巩固有各自的读取与维护入口。 [实际入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/memory/MemoryOperations.tsx) · [专项执行入口](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/e2e/five/p5.mjs) |


## 1. 范围与证据口径

- 覆盖本域 6 个 PRD；每个 PRD 至少一个主用例，另设空/错误/权限 3 个域级用例。
- 自动化层级：component / integration / E2E；当前仅登记目标层级，**尚未接线到 CI**。
- 证据：没有实际执行记录就写 `missing`；存在旧测试计划只能写“文件存在，未执行”，不得写“通过”。
- 数据：隔离 fixture + mock；不读取生产数据库/真实用户文件。
- 不跳过：标 `skip` 的用例必须在“当前证据”说明原因与 owner；无原因视为未覆盖。

## 2. 用例

<a id="tc-p5-001"></a>
#### TC-P5-001 · PRD-MEM-001 记忆条目·作用域·搜索

- 对应 PRD：`PRD-MEM-001`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从记忆入口定位“记忆条目·作用域·搜索”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-MEM-001-01` 主路径通过；`AC-MEM-001-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 历史执行记录：**pass** — 2026-11-20 `cd backend && go test ./... -count=1 -json`（**223/223 PASS**，exit 0；日志 `.tmp/backend-fulltest-20261120.jsonl`）中的 `TestM3RememberVisibilityAndFTS`、`TestM3ConflictVisibleAndItemsShape`、`TestM3MemoryInjectionIntoChat`、`TestM3RestartPersistence`、`TestSearchChineseTrigramAndShortLike`、`TestScopeIsolationAndTaskDoneCandidate`；直接覆盖主路径。未覆盖：无 HTTP 层、前端记忆页、召回质量/性能矩阵；不能证明产品 AC 全量。PRD 覆盖仍 partial。
- 实现状态：`implemented`

<a id="tc-p5-002"></a>
#### TC-P5-002 · PRD-MEM-006 记忆迁移与索引

- 对应 PRD：`PRD-MEM-006`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从记忆入口定位“记忆迁移与索引”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-MEM-006-01` 主路径通过；`AC-MEM-006-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 历史执行记录：**pass** — v11 独立验收在 macOS 与 Windows 对 `AC-MEM-006-01/02` 完整断言通过；包含真实迁移、进程重启后数据/索引持久性及边界排行校验。准确报告与运行命令见 `specs/test/ten-domain-acceptance.md`（冻结版索引）。
- 实现状态：`implemented`

<a id="tc-p5-003"></a>
#### TC-P5-003 · PRD-MEM-002 实体·关系·金字塔

- 对应 PRD：`PRD-MEM-002`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从记忆入口定位“实体·关系·金字塔”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-MEM-002-01` 主路径通过；`AC-MEM-002-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 历史执行记录：**partial** — 2026-11-20 `cd backend && go test ./... -count=1 -json`（**223/223 PASS**，exit 0）中的 `TestM21MemoryV3Pipeline`；仅覆盖部分路径。未覆盖：实体/图谱/金字塔 HTTP、权限与失败路径未覆盖；保持 partial。
- 实现状态：`implemented`

<a id="tc-p5-004"></a>
#### TC-P5-004 · PRD-MEM-003 冲突与争议保留

- 对应 PRD：`PRD-MEM-003`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从记忆入口定位“冲突与争议保留”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-MEM-003-01` 主路径通过；`AC-MEM-003-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 历史执行记录：**pass** — 2026-11-20 `cd backend && go test ./... -count=1 -json`（**223/223 PASS**，exit 0；日志 `.tmp/backend-fulltest-20261120.jsonl`）中的 `TestM22RecallR1`、`TestM27RecallR2DefaultOn`、`TestM27RecallR2SwitchAndVectorDegrade`、`TestM27RecallR2TwoHopAndAgentic`；直接覆盖主路径。未覆盖：无真实数据质量/延迟、前端展示与权限矩阵。PRD 覆盖仍 partial。
- 实现状态：`implemented`

<a id="tc-p5-005"></a>
#### TC-P5-005 · PRD-MEM-004 召回 R1/R2

- 对应 PRD：`PRD-MEM-004`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从记忆入口定位“召回 R1/R2”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-MEM-004-01` 主路径通过；`AC-MEM-004-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 历史执行记录：**pass** — 2026-11-20 `cd backend && go test ./... -count=1 -json`（**223/223 PASS**，exit 0；日志 `.tmp/backend-fulltest-20261120.jsonl`）中的 `TestM30ConsolidationCandidatesMergeAndIdempotency`、`TestM30ConsolidationDefaultEnabled`、`TestM30FactKeyExtraction`、`TestM32LocalVectorRecallAndFusion`、`TestM32VectorDefaultOff`、`TestM31RecallEntityBindingNoSelfLock`；直接覆盖主路径。未覆盖：无前端、无跨进程/重启后的端到端验证。PRD 覆盖仍 partial。
- 实现状态：`implemented`

<a id="tc-p5-006"></a>
#### TC-P5-006 · PRD-MEM-005 向量召回与巩固

- 对应 PRD：`PRD-MEM-005`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从记忆入口定位“向量召回与巩固”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-MEM-005-01` 主路径通过；`AC-MEM-005-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration（API 级，未接线）
- 历史执行记录：**pass** — 2026-11-20 `cd backend && go test ./... -count=1 -json`（**223/223 PASS**，exit 0；日志 `.tmp/backend-fulltest-20261120.jsonl`）中的 `TestM3MemoryInjectionIntoChat`、`TestM3RestartPersistence`、`TestScopeIsolationAndTaskDoneCandidate`、`TestM3RememberVisibilityAndFTS`；直接覆盖主路径。未覆盖：无 HTTP 删除/权限/失败路径。PRD 覆盖仍 partial。
- 实现状态：`implemented`


### 2.x 域级边界用例

<a id="tc-p5-e1"></a>
#### TC-P5-E1 · 空/加载

- 对应 PRD：本域 P0 功能点
- 前置：空数据与加载中状态 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：空态可见，加载不闪烁；加载结束进入正确状态；不展示假 0。
- 自动化层级：integration（API 级，未接线）
- 历史执行记录：**partial** — 2026-11-21 `go test ./cmd/simo -run TestP5MemoryEmptyAndUnknownContract` PASS（`backend/cmd/simo/contract_edges_test.go`）：空库 `/api/memory/items`、V3 `type=fact` 返回 `ok:true` + 空数组；非法 `limit=abc` 回退默认值；空 `scopes` 返回 200。未覆盖：前端 loading/空态渲染，保持 partial。

<a id="tc-p5-e2"></a>
#### TC-P5-E2 · 错误/恢复

- 对应 PRD：本域 P0 功能点
- 前置：接口失败、超时或权限不足 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：错误提示可见，重试/返回可用；失败不写脏数据、不重复提交。
- 自动化层级：integration（API 级，未接线）
- 历史执行记录：**partial** — 2026-11-21 `go test ./cmd/simo -run TestP5MemoryEmptyAndUnknownContract` PASS：未知 `/api/memory/items/does-not-exist` 返回 404 + `ok:false` + `error`；空库读取不返回 500/HTML。未覆盖：超时/数据库失败、前端错误提示与重试，保持 partial。

<a id="tc-p5-e3"></a>
#### TC-P5-E3 · 响应式/键盘/权限

- 对应 PRD：本域 P0 功能点
- 前置：375px、键盘与权限边界 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：无横向溢出；键盘可完成主路径；越权被默认拒绝。
- 自动化层级：integration（API 级，未接线）
- 当前证据：940cddc 的系统 Chrome 在375px宽度以键盘进入记忆页，逐一操作条目、实体与金字塔、争议、召回、维护及索引重建，并核页面回读和焦点。开发原件含7张截图。正式候选单独验收。[可复跑用例](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/e2e/five/p5-accessibility.mjs)。2026-11-20 初记为 missing。


## 3. 验收映射（A1–A8）

| A | 覆盖用例 | 说明 |
|---|---|---|
| A1 | 每个 PRD 的 `TC-P5-NNN` | P0 主路径逐项执行；证据见各用例“当前证据” |
| A2 | `TC-P5-E1` / `TC-P5-E2` | 空/加载/错误/权限反馈 |
| A3 | `TC-P5-E3` | 键盘/焦点；纯后端域 N/A |
| A4 | `TC-P5-E3` | 375px；纯后端域 N/A |
| A5 | 所有用例 | 无假 0/假成功；未实现项标注 |
| A6 | `TC-P5-E3` + 权限相关 PRD | 默认拒绝/隔离 |
| A7 | 本文件 §4 | unimplemented 不进入通过统计 |
| A8 | 本表 + §4 | 每项有证据/缺口字段 |

## 4. 历史版本的未实现与缺口

- **unimplemented**：无。`PRD-MEM-006` 的两条 AC 已在 v11 双平台完整通过。
- **历史基线用例级证据**：9 个旧用例 **pass 4 / partial 3 / missing 2**；v11 为 MEM-006 新增的独立双平台验收通过两条 AC。
- **产品实现状态**：**1 implemented / 5 partial / 0 unimplemented**。覆盖轴独立维护；CHG-LEGACY-P5-MEM 是历史归档包，尚不因此自动转 covered。
- 旧记录（按当时版本）　**未覆盖**：域级 **E3** 仍 missing（E1/E2 已升 partial）；新增/更新/删除/冲突的 HTTP 路径、前端记忆视图、权限/375 无测试。
- **证据命令/入口**：后端 `cd backend && go test ./... -count=1 -json`（**223/223 PASS**，exit 0；日志 `.tmp/backend-fulltest-20261120.jsonl`）；前端证据不适用于本域或未覆盖本域。
- **限制**：本域 E2E/前端证据只覆盖既有 UI 路径；后端 223 PASS 只证明既有测试通过，不证明产品 AC 完成。Playwright Test 普通路径受沙箱限制，CI 未实跑。
- **不得宣称**：MEM-006 已按其两条 PRD AC 在 v11 双平台通过；这不代表其余 P5 PRD 或旧 E3 用例已完成，也不自动补齐 legacy change package 的覆盖链。

## 5. 执行后的回写

1. 每个用例记录命令、环境、时间、结果（pass/fail/skip+原因）。
2. 结果写回本文件“当前证据”，并在 `../../../docs/product/TRACEABILITY.md` 更新覆盖状态。
3. 失败必须开缺陷/变更包；不得只改测试断言来“通过”。
