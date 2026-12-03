# P10 · 指标（产品域 Spec）

状态：**active**（产品域 spec；实现状态逐项标注，不把接口存在当产品完成）
> 产品域：`P10`；技术域码：`METRIC`；ID 规则见 [`../../../docs/product/ID-SPEC.md`](../../../docs/product/ID-SPEC.md)。
> 对应测试计划：[`../../test/P10-METRIC/test-plan.md`](../../test/P10-METRIC/test-plan.md)；功能树：[`../../../docs/product/TREE.md`](../../../docs/product/TREE.md)；追溯：[TRACEABILITY.md](../../../docs/product/TRACEABILITY.md)。

## 1. 目标

把“指标”从零散接口/旧 FE 规格收敛成可验收的产品能力：明确场景、行为、AC 与实现状态；**未实现的能力标 `unimplemented`，不得写成已完成**。

本域覆盖 6 个 L3 功能点：implemented 6、partial 0、unimplemented 0。追溯覆盖为 6 covered / 0 partial / 0 gap，见 TRACEABILITY。

## 2. 非目标

- 不在本 spec 定义具体组件视觉与代码结构；组件契约见 `specs/COMP-*`，变更开发 spec 见 `specs/changes/<CHG>/`。
- 不把后端路由/数据库表存在等同于用户可用；没有入口或没有证据的能力最多算 `partial`。
- 不为本域每个功能点新建独立 spec；功能点在本文档内以 PRD 章节维护。
- 不在本轮修改代码、测试或部署。

## 3. 场景

- S1 性能与质量：用户从指标入口完成性能与质量相关任务；正常、空、加载、错误与权限不足都必须有可见结果。
- S2 延迟与窗口：用户从指标入口完成延迟与窗口相关任务；正常、空、加载、错误与权限不足都必须有可见结果。
- S3 明细与导出：用户从指标入口完成明细与导出相关任务；正常、空、加载、错误与权限不足都必须有可见结果。

## 4. 功能点与需求

> 每个功能点包含：PRD、优先级、实现状态、落地前差距、目标行为、AC。目标行为是**产品要求**，不是“已经实现”的声明。

### 4.1 L2 · 性能与质量

#### PRD-METRIC-001 · 系统性能指标
<a id="prd-metric-001"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [FE-008](../../FE-008-metrics-dashboard/spec.md)；开发 [FE-008](../../FE-008-metrics-dashboard/spec.md) / [M1](../../../docs/m1-contract.md)；组件 —；任务卡 [前端任务](../../../docs/tasks/frontend.md)
- 落地前差距（历史审计）：指标口径只存在于仪表盘文档。
- 当前剩余缺口：AC-METRIC-001-01/02 独立真浏览器全通过；CHANGE/开发/组件/任务/TEST/双平台执行链已补录，追溯为 covered。
- 目标行为：系统在“指标 / 性能与质量”中提供“系统性能指标”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-METRIC-001-01` 主路径：用户能完成“系统性能指标”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-METRIC-001-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

#### PRD-METRIC-002 · 任务质量指标
<a id="prd-metric-002"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [FE-008](../../FE-008-metrics-dashboard/spec.md)；开发 [FE-008](../../FE-008-metrics-dashboard/spec.md) / [M18](../../../docs/m18-contract.md)；组件 —；任务卡 [前端任务](../../../docs/tasks/frontend.md)
- 落地前差距（历史审计）：完成率/一次完成/返工数据不全；无产品 AC。
- 当前剩余缺口：AC-METRIC-002-01/02 独立真浏览器全通过；CHANGE/开发/组件/任务/TEST/双平台执行链已补录，追溯为 covered。
- 目标行为：系统在“指标 / 性能与质量”中提供“任务质量指标”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-METRIC-002-01` 主路径：用户能完成“任务质量指标”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-METRIC-002-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

### 4.2 L2 · 延迟与窗口

#### PRD-METRIC-003 · 延迟 p50/p90
<a id="prd-metric-003"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [FE-008](../../FE-008-metrics-dashboard/spec.md)；开发 [FE-008](../../FE-008-metrics-dashboard/spec.md) / [M1](../../../docs/m1-contract.md)；组件 —；任务卡 [前端任务](../../../docs/tasks/frontend.md)
- 落地前差距（历史审计）：TTFT/耗时分位数未完整采集；无延迟口径测试。
- 当前剩余缺口：AC-METRIC-003-01/02 独立真浏览器全通过；CHANGE/开发/组件/任务/TEST/双平台执行链已补录，追溯为 covered。
- 目标行为：系统在“指标 / 延迟与窗口”中提供“延迟 p50/p90”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-METRIC-003-01` 主路径：用户能完成“延迟 p50/p90”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-METRIC-003-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

#### PRD-METRIC-004 · 7/30 天窗口与 partial
<a id="prd-metric-004"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [FE-008](../../FE-008-metrics-dashboard/spec.md)；开发 [FE-008](../../FE-008-metrics-dashboard/spec.md) / [M1](../../../docs/m1-contract.md)；组件 —；任务卡 [前端任务](../../../docs/tasks/frontend.md)
- 落地前差距（历史审计）：时区/今日未完整已有实现但无产品级 AC。
- 当前剩余缺口：AC-METRIC-004-01/02 独立真浏览器全通过；CHANGE/开发/组件/任务/TEST/双平台执行链已补录，追溯为 covered。
- 目标行为：系统在“指标 / 延迟与窗口”中提供“7/30 天窗口与 partial”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-METRIC-004-01` 主路径：用户能完成“7/30 天窗口与 partial”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-METRIC-004-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

### 4.3 L2 · 明细与导出

#### PRD-METRIC-005 · 明细表与口径说明
<a id="prd-metric-005"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [FE-008](../../FE-008-metrics-dashboard/spec.md)；开发 [FE-008](../../FE-008-metrics-dashboard/spec.md) / [M1](../../../docs/m1-contract.md)；组件 —；任务卡 [前端任务](../../../docs/tasks/frontend.md)
- 落地前差距（历史审计）：口径变更流程未定义。
- 当前剩余缺口：AC-METRIC-005-01/02 独立真浏览器全通过；CHANGE/开发/组件/任务/TEST/双平台执行链已补录，追溯为 covered。
- 目标行为：系统在“指标 / 明细与导出”中提供“明细表与口径说明”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-METRIC-005-01` 主路径：用户能完成“明细表与口径说明”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-METRIC-005-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

#### PRD-METRIC-006 · 导出·对比·告警
<a id="prd-metric-006"></a>

- 优先级：P2
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P10-METRIC 当前增补](../../changes/CHG-LEGACY-P10-METRIC/spec.md#p10-current-prd-ac)；开发 [P10 前端/后端契约](../../changes/CHG-LEGACY-P10-METRIC/frontend.md) / [backend](../../changes/CHG-LEGACY-P10-METRIC/backend.md)；组件 [FE-008 当前增量契约](../../FE-008-metrics-dashboard/spec.md#p10-metric-006-addendum)；任务卡 [P10-T7](../../changes/CHG-LEGACY-P10-METRIC/tasks.md#p10-current-tasks) / [P10-T8](../../changes/CHG-LEGACY-P10-METRIC/tasks.md#p10-current-tasks)
- 落地前差距（历史审计）：未实现；无导出/告警测试。
- 当前剩余缺口：AC-METRIC-006-01/02 独立真浏览器全通过，包括真实 CSV、窗口比较、样本阈值告警与持久化配置；当前 CHANGE、前后端与组件增量契约、任务卡、TEST 及双平台独立执行证据均已补录；追溯为 covered。
> 状态提示：截至 2026-12-04，当前 P10 六类追溯产物与 7a8a16dadd99c0f118372377fd7d5ecc55c2fc67 双平台独立 AC 证据已核验；六项 PRD 均为 `covered`。

- 目标行为：系统在“指标 / 明细与导出”中提供“导出·对比·告警”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-METRIC-006-01` 主路径：用户能完成“导出·对比·告警”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-METRIC-006-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。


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
| `PRD-METRIC-001` | 系统性能指标 | `implemented` | 实际样本、窗口与错误/恢复路径已实现，AC 全通过；追溯覆盖 `covered`。 |
| `PRD-METRIC-002` | 任务质量指标 | `implemented` | 真实任务质量分子/分母和零样本边界已实现，AC 全通过；追溯覆盖 `covered`。 |
| `PRD-METRIC-003` | 延迟 p50/p90 | `implemented` | 真实回复/TTFT 采样分位及错误恢复已实现，AC 全通过；追溯覆盖 `covered`。 |
| `PRD-METRIC-004` | 7/30 天窗口与 partial | `implemented` | 窗口、时区、当日 partial 和窄屏键盘路径已实现，AC 全通过；追溯覆盖 `covered`。 |
| `PRD-METRIC-005` | 明细表与口径说明 | `implemented` | 真实明细和失败后重试恢复已实现，AC 全通过；追溯覆盖 `covered`。 |
| `PRD-METRIC-006` | 导出·对比·告警 | `implemented` | CSV、周期对比、阈值告警及持久配置已实现，AC 双平台全通过；追溯覆盖 `covered`。 |

**未实现项（unimplemented）**：无。实现状态与追溯覆盖状态分开维护；详见 [test-plan](../../test/P10-METRIC/test-plan.md) 的 AC 证据汇总。

> 说明：`implemented` 只表示“有验收/可运行实现”的现状摘要；不等于本 spec 的 AC 已全部重跑。所有执行证据见测试计划的“当前证据”列。

## 7. 依赖、风险与待确认

- 依赖：`METRIC` 的能力必须与现有 FE/COMP/契约一致；冲突时以本 spec 的产品行为为准，并开变更包修正。
- 风险：FE-008 首版曾把对比/导出/告警列为非目标；当前扩展契约已在 FE-008 追加并链接到 P10-006，须与未来改动保持同步。
- 待确认：指标定义和告警阈值的后续产品维护；当前六类追溯链和 AC 已由同 SHA 双平台独立签收。
- 证据：测试计划 [`../../test/P10-METRIC/test-plan.md`](../../test/P10-METRIC/test-plan.md)、CHG-LEGACY-P10-METRIC dated supplement 与 FE-008 component addendum。
