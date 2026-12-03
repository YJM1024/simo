# P7 · 调度（产品域 Spec）

状态：**active**（产品域 spec；实现状态逐项标注，不把接口存在当产品完成）
> 产品域：`P7`；技术域码：`SCHED`；ID 规则见 [`../../../docs/product/ID-SPEC.md`](../../../docs/product/ID-SPEC.md)。
> 对应测试计划：[`../../test/P7-SCHED/test-plan.md`](../../test/P7-SCHED/test-plan.md)；功能树：[`../../../docs/product/TREE.md`](../../../docs/product/TREE.md)；追溯：[TRACEABILITY.md](../../../docs/product/TRACEABILITY.md)。

## 1. 目标

把“调度”从零散接口/旧 FE 规格收敛成可验收的产品能力：明确场景、行为、AC 与实现状态；**未实现的能力标 `unimplemented`，不得写成已完成**。

本域覆盖 5 个 L3 功能点：implemented 5、partial 0、unimplemented 0。追溯覆盖为 5 covered / 0 partial / 0 gap，见 TRACEABILITY。

## 2. 非目标

- 不在本 spec 定义具体组件视觉与代码结构；组件契约见 `specs/COMP-*`，变更开发 spec 见 `specs/changes/<CHG>/`。
- 不把后端路由/数据库表存在等同于用户可用；没有入口或没有证据的能力最多算 `partial`。
- 不为本域每个功能点新建独立 spec；功能点在本文档内以 PRD 章节维护。
- 不在本轮修改代码、测试或部署。

## 3. 场景

- S1 任务与列表：用户从调度入口完成任务与列表相关任务；正常、空、加载、错误与权限不足都必须有可见结果。
- S2 执行与幂等：用户从调度入口完成执行与幂等相关任务；正常、空、加载、错误与权限不足都必须有可见结果。
- S3 规则与时区：用户从调度入口完成规则与时区相关任务；正常、空、加载、错误与权限不足都必须有可见结果。
- S4 失败与通知：用户从调度入口完成失败与通知相关任务；正常、空、加载、错误与权限不足都必须有可见结果。

## 4. 功能点与需求

> 每个功能点包含：PRD、优先级、实现状态、落地前差距、目标行为、AC。目标行为是**产品要求**，不是“已经实现”的声明。

### 4.1 L2 · 任务与列表

#### PRD-SCHED-001 · 定时任务 CRUD
<a id="prd-sched-001"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P7-SCHED](../../changes/CHG-LEGACY-P7-SCHED/spec.md)；开发 [M13](../../../docs/m13-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md) / [P7 UI 与验收任务](../../changes/CHG-LEGACY-P7-SCHED/tasks.md#p7-current-tasks)
- 落地前差距（历史审计）：后端 CRUD 存在，前端无调度页；
- 当前剩余缺口：AC-SCHED-001-01/02 已于独立 Chrome 158 真浏览器全通过（详见 [test-plan](../../test/P7-SCHED/test-plan.md)）；当前 CHANGE/开发契约/任务卡/TEST/执行证据链已补录；AC 双平台 full，追溯为 covered。
- 目标行为：系统在“调度 / 任务与列表”中提供“定时任务 CRUD”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SCHED-001-01` 主路径：用户能完成“定时任务 CRUD”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SCHED-001-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

#### PRD-SCHED-002 · 列表与下次运行时间
<a id="prd-sched-002"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P7-SCHED](../../changes/CHG-LEGACY-P7-SCHED/spec.md)；开发 [M13](../../../docs/m13-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md) / [P7 UI 与验收任务](../../changes/CHG-LEGACY-P7-SCHED/tasks.md#p7-current-tasks)
- 落地前差距（历史审计）：仅后端返回；时区/下次运行口径未产品化。
- 当前剩余缺口：AC-SCHED-002-01/02 已于独立 Chrome 158 真浏览器全通过（详见 [test-plan](../../test/P7-SCHED/test-plan.md)）；当前 CHANGE/开发契约/任务卡/TEST/执行证据链已补录；AC 双平台 full，追溯为 covered。
- 目标行为：系统在“调度 / 任务与列表”中提供“列表与下次运行时间”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SCHED-002-01` 主路径：用户能完成“列表与下次运行时间”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SCHED-002-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

### 4.2 L2 · 执行与幂等

#### PRD-SCHED-003 · 立即运行与幂等
<a id="prd-sched-003"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P7-SCHED](../../changes/CHG-LEGACY-P7-SCHED/spec.md)；开发 [M13](../../../docs/m13-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md) / [P7 UI 与验收任务](../../changes/CHG-LEGACY-P7-SCHED/tasks.md#p7-current-tasks)
- 落地前差距（历史审计）：run-now 后端存在；重复触发/并发幂等未验收。
- 当前剩余缺口：AC-SCHED-003-01/02 已于独立 Chrome 158 真浏览器全通过（含多毫秒重复触发幂等）；当前 CHANGE/开发契约/任务卡/TEST/执行证据链已补录；AC 双平台 full，追溯为 covered。
- 目标行为：系统在“调度 / 执行与幂等”中提供“立即运行与幂等”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SCHED-003-01` 主路径：用户能完成“立即运行与幂等”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SCHED-003-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

### 4.3 L2 · 规则与时区

#### PRD-SCHED-004 · 重复规则与时区
<a id="prd-sched-004"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P7-SCHED](../../changes/CHG-LEGACY-P7-SCHED/spec.md)；开发 [M13](../../../docs/m13-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md) / [P7 UI 与验收任务](../../changes/CHG-LEGACY-P7-SCHED/tasks.md#p7-current-tasks)
- 落地前差距（历史审计）：规则解析存在；DST/非法规则/边界无测试。
- 当前剩余缺口：AC-SCHED-004-01/02 已于独立 Chrome 158 真浏览器全通过；DST/时区边界测试仍需补充，当前六类产物链及 AC 双平台证据齐全，追溯为 covered。
- 目标行为：系统在“调度 / 规则与时区”中提供“重复规则与时区”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SCHED-004-01` 主路径：用户能完成“重复规则与时区”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SCHED-004-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

### 4.4 L2 · 失败与通知

#### PRD-SCHED-005 · 失败·重试·通知
<a id="prd-sched-005"></a>

- 优先级：P2
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P7-SCHED](../../changes/CHG-LEGACY-P7-SCHED/spec.md)；开发 [M13](../../../docs/m13-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md) / [P7 UI 与验收任务](../../changes/CHG-LEGACY-P7-SCHED/tasks.md#p7-current-tasks)
- 落地前差距（历史审计）：失败重试/通知未实现；无产品规则。
- 当前剩余缺口：AC-SCHED-005-01/02 已于独立 Chrome 158 真浏览器全通过，包含跨页面持久失败通知、重试成功回执和重启后回读；当前 CHANGE/前后端契约/任务卡/TEST/双平台执行证据链已补录，追溯为 covered。
> 状态提示：截至 2026-12-04，当前 P7 六类追溯产物与 7a8a16dadd99c0f118372377fd7d5ecc55c2fc67 双平台独立 AC 证据已核验；五项 PRD 均为 `covered`。

- 目标行为：系统在“调度 / 失败与通知”中提供“失败·重试·通知”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SCHED-005-01` 主路径：用户能完成“失败·重试·通知”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SCHED-005-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。


## 5. 验收标准（A1–A8）

| ID | 验收标准 | 适用性 |
|---|---|---|
| A1 | 本域全部 P0 PRD 的主路径可走通，结果与状态一致 | 必验 |
| A2 | 空、加载、错误、权限不足至少各有一条可见反馈，不静默失败 | 必验 |
| A3 | 有 UI 的功能点可用键盘完成主路径，焦点可见；纯后端域标 N/A 并说明 | 有 UI 必验，否则 N/A |
| A4 | 有 UI 的功能点在 375px 宽度不横向溢出、不遮挡主操作；纯后端域 N/A | 有 UI 必验，否则 N/A |
| A5 | 不展示假 0/假成功；未实现/无证据项在界面与文档中明确标注 | 必验 |
| A6 | 权限/隔离类功能默认拒绝，越权路径不因前端隐藏按钮而被视为安全 | 涉及权限/团队/文件必验 |
| A7 | `unimplemented` 项在 TREE/TRACEABILITY/spec 中一致标注，且不被计入 covered | 必验 |
| A8 | 每个 A/PRD 至少映射一个测试用例；当前证据缺失的写 `missing`，不得写“通过” | 必验 |

## 6. 当前实现状态与未实现项

| PRD | 功能点 | 状态 | 说明 |
|---|---|---|---|
| `PRD-SCHED-001` | 定时任务 CRUD | `implemented` | CRUD UI 与后端已实现，AC-SCHED-001-01/02 双平台 Chrome 独立通过；追溯覆盖 `covered`。 |
| `PRD-SCHED-002` | 列表与下次运行时间 | `implemented` | 列表、时区和下次运行显示已实现，AC-SCHED-002-01/02 双平台 Chrome 独立通过；追溯覆盖 `covered`。 |
| `PRD-SCHED-003` | 立即运行与幂等 | `implemented` | 即时运行及重复触发幂等已实现，AC-SCHED-003-01/02 双平台 Chrome 独立通过；追溯覆盖 `covered`。 |
| `PRD-SCHED-004` | 重复规则与时区 | `implemented` | Cron/时区配置与错误恢复已实现，AC-SCHED-004-01/02 双平台 Chrome 独立通过；DST 专项仍属域级扩展边界，追溯覆盖 `covered`。 |
| `PRD-SCHED-005` | 失败·重试·通知 | `implemented` | 持久通知、重试与重启回读已实现，AC-SCHED-005-01/02 双平台 Chrome 独立通过；追溯覆盖 `covered`。 |

**未实现项（unimplemented）**：无。实现状态与追溯覆盖状态分开维护；见 [test-plan](../../test/P7-SCHED/test-plan.md) 的 AC 证据汇总。

> 说明：`implemented` 只表示“有验收/可运行实现”的现状摘要；不等于本 spec 的 AC 已全部重跑。所有执行证据见测试计划的“当前证据”列。

## 7. 依赖、风险与待确认

- 依赖：`SCHED` 的能力必须与现有 FE/COMP/契约一致；冲突时以本 spec 的产品行为为准，并开变更包修正。
- 风险：M13 是后端原始契约；当前页面交互契约以 CHG-LEGACY-P7-SCHED 的 2026-12-04 前端补充为准。
- 待确认：DST / 时区边界扩展测试；现列产品 AC 和六类追溯链已有独立双平台签收。
- 证据：测试计划 [`../../test/P7-SCHED/test-plan.md`](../../test/P7-SCHED/test-plan.md) 与对应 CHG-LEGACY dated supplement。
