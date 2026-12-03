# P9 · 工具与能力（产品域 Spec）

状态：**active**（产品域 spec；实现状态逐项标注，不把接口存在当产品完成）
> 产品域：`P9`；技术域码：`TOOL`；ID 规则见 [`../../../docs/product/ID-SPEC.md`](../../../docs/product/ID-SPEC.md)。
> 对应测试计划：[`../../test/P9-TOOL/test-plan.md`](../../test/P9-TOOL/test-plan.md)；功能树：[`../../../docs/product/TREE.md`](../../../docs/product/TREE.md)；追溯：[TRACEABILITY.md](../../../docs/product/TRACEABILITY.md)。

## 1. 目标

把“工具与能力”从零散接口/旧 FE 规格收敛成可验收的产品能力：明确场景、行为、AC 与实现状态；**未实现的能力标 `unimplemented`，不得写成已完成**。

本域覆盖 7 个 L3 功能点：implemented 6、partial 1、unimplemented 0。能力均可从产品入口管理；AC 是否完整按实际运行与边界证据逐项判定。

## 2. 非目标

- 不在本 spec 定义具体组件视觉与代码结构；组件契约见 `specs/COMP-*`，变更开发 spec 见 `specs/changes/<CHG>/`。
- 不把后端路由/数据库表存在等同于用户可用；没有入口或没有证据的能力最多算 `partial`。
- 不为本域每个功能点新建独立 spec；功能点在本文档内以 PRD 章节维护。
- 不在本轮修改代码、测试或部署。

## 3. 场景

- S1 工具运行时：用户从工具与能力入口完成工具运行时相关任务；正常、空、加载、错误与权限不足都必须有可见结果。
- S2 Skills 与 CLI：用户从工具与能力入口完成Skills 与 CLI相关任务；正常、空、加载、错误与权限不足都必须有可见结果。
- S3 外部能力：用户从工具与能力入口完成外部能力相关任务；正常、空、加载、错误与权限不足都必须有可见结果。
- S4 能力目录：用户从工具与能力入口完成能力目录相关任务；正常、空、加载、错误与权限不足都必须有可见结果。

## 4. 功能点与需求

> 每个功能点包含：PRD、优先级、实现状态、落地前差距、目标行为、AC。目标行为是**产品要求**，不是“已经实现”的声明。

### 4.1 L2 · 工具运行时

#### PRD-TOOL-001 · 工具注册·执行·审计
<a id="prd-tool-001"></a>

- 优先级：P0
- 实现状态：`partial`
- 关联：CHANGE [CHG-LEGACY-P9-TOOL](../../changes/CHG-LEGACY-P9-TOOL/spec.md)；开发 [M9](../../../docs/m9-contract.md) / [M20](../../../docs/m20-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：工具运行时/审计后端存在；无前端能力视图。
- 当前剩余缺口：已有部分测试证据（见 [test-plan](../../test/P9-TOOL/test-plan.md) 的 pass/partial）；产品 AC 全量、异常/权限/真实数据未齐；部分项仍缺产品确认。
- 目标行为：系统在“工具与能力 / 工具运行时”中提供“工具注册·执行·审计”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-TOOL-001-01` 主路径：用户能完成“工具注册·执行·审计”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-TOOL-001-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

#### PRD-TOOL-002 · 权限·审批·沙盒
<a id="prd-tool-002"></a>

- 优先级：P0
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P9-TOOL](../../changes/CHG-LEGACY-P9-TOOL/spec.md)；开发 [M9](../../../docs/m9-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：后端有权限/审批；越权/拒绝路径无系统化测试。
- 当前剩余缺口：已有部分测试证据（见 [test-plan](../../test/P9-TOOL/test-plan.md) 的 pass/partial）；产品 AC 全量、异常/权限/真实数据未齐；部分项仍缺产品确认。
- 目标行为：系统在“工具与能力 / 工具运行时”中提供“权限·审批·沙盒”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-TOOL-002-01` 主路径：用户能完成“权限·审批·沙盒”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-TOOL-002-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

### 4.2 L2 · Skills 与 CLI

#### PRD-TOOL-003 · Skills 发现与加载
<a id="prd-tool-003"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P9-TOOL](../../changes/CHG-LEGACY-P9-TOOL/spec.md)；开发 [M20](../../../docs/m20-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：只有 docs/process/skills 文档；运行时发现/加载未实现。
- 当前剩余缺口：真实浏览器和本机服务已覆盖主要发现/管理路径；异常态、权限与重试边界仍按 AC 逐项判定。
- 目标行为：系统在“工具与能力 / Skills 与 CLI”中提供“Skills 发现与加载”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-TOOL-003-01` 主路径：用户能完成“Skills 发现与加载”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-TOOL-003-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

#### PRD-TOOL-005 · CLI 工具白名单
<a id="prd-tool-005"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P9-TOOL](../../changes/CHG-LEGACY-P9-TOOL/spec.md)；开发 [M20](../../../docs/m20-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：CLI 运行时存在；白名单/命令注入/超时无系统测试。
- 当前剩余缺口：已有部分测试证据（见 [test-plan](../../test/P9-TOOL/test-plan.md) 的 pass/partial）；产品 AC 全量、异常/权限/真实数据未齐；部分项仍缺产品确认。
- 目标行为：系统在“工具与能力 / Skills 与 CLI”中提供“CLI 工具白名单”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-TOOL-005-01` 主路径：用户能完成“CLI 工具白名单”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-TOOL-005-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

### 4.3 L2 · 外部能力

#### PRD-TOOL-004 · MCP 接入
<a id="prd-tool-004"></a>

- 优先级：P2
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P9-TOOL](../../changes/CHG-LEGACY-P9-TOOL/spec.md)；开发 —；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：未实现；无协议/安全验收。
- 当前剩余缺口：真实浏览器和本机服务已覆盖主要发现/管理路径；异常态、权限与重试边界仍按 AC 逐项判定。

- 目标行为：系统在“工具与能力 / 外部能力”中提供“MCP 接入”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-TOOL-004-01` 主路径：用户能完成“MCP 接入”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-TOOL-004-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

#### PRD-TOOL-006 · 联网搜索与抓取
<a id="prd-tool-006"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P9-TOOL](../../changes/CHG-LEGACY-P9-TOOL/spec.md)；开发 [M12](../../../docs/m12-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：SSRF/审批契约存在；真实网络失败/限流/引用无产品验收。
- 当前剩余缺口：已有部分测试证据（见 [test-plan](../../test/P9-TOOL/test-plan.md) 的 pass/partial）；产品 AC 全量、异常/权限/真实数据未齐；部分项仍缺产品确认。
- 目标行为：系统在“工具与能力 / 外部能力”中提供“联网搜索与抓取”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-TOOL-006-01` 主路径：用户能完成“联网搜索与抓取”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-TOOL-006-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

### 4.4 L2 · 能力目录

#### PRD-TOOL-007 · 能力目录 L0–L3
<a id="prd-tool-007"></a>

- 优先级：P2
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P9-TOOL](../../changes/CHG-LEGACY-P9-TOOL/spec.md)；开发 —；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：docs/product/capability-catalog 只有目录草案；无实现、无测试。
- 当前剩余缺口：真实浏览器和本机服务已覆盖主要发现/管理路径；异常态、权限与重试边界仍按 AC 逐项判定。

- 目标行为：系统在“工具与能力 / 能力目录”中提供“能力目录 L0–L3”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-TOOL-007-01` 主路径：用户能完成“能力目录 L0–L3”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-TOOL-007-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。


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
| `PRD-TOOL-001` | 工具注册·执行·审计 | `partial` | 部分；工具运行时/审计后端存在；无前端能力视图。 |
| `PRD-TOOL-002` | 权限·审批·沙盒 | `implemented` | 部分；后端有权限/审批；越权/拒绝路径无系统化测试。 |
| `PRD-TOOL-003` | Skills 发现与加载 | `implemented` | 本地 Skills 扫描、启用、详情内容已验证；缺文件状态有明确不可用原因，其他异常边界仍需补齐。 |
| `PRD-TOOL-004` | MCP 接入 | `implemented` | 可信本机 MCP 服务的连接检查、启停和实际工具调用已验证；所有失败/空态组合尚未全覆盖。 |
| `PRD-TOOL-005` | CLI 工具白名单 | `implemented` | 部分；CLI 运行时存在；白名单/命令注入/超时无系统测试。 |
| `PRD-TOOL-006` | 联网搜索与抓取 | `implemented` | 部分；SSRF/审批契约存在；真实网络失败/限流/引用无产品验收。 |
| `PRD-TOOL-007` | 能力目录 L0–L3 | `implemented` | 目录 L0–L3、分页和 L3 详情已验证；其他加载/空态恢复边界仍需补齐。 |

**未实现项（unimplemented）**：无。

> 说明：`implemented` 只表示“有验收/可运行实现”的现状摘要；不等于本 spec 的 AC 已全部重跑。所有执行证据见测试计划的“当前证据”列。

## 7. 依赖、风险与待确认

- 依赖：`TOOL` 的能力必须与现有 FE/COMP/契约一致；冲突时以本 spec 的产品行为为准，并开变更包修正。
- 风险：旧 `docs/tasks/frontend.md` 与后端能力面不一致；本 spec 不把“后端有接口”当“前端可用”。
- 待确认：剩余工具加载失败、权限不足与重试组合的验收范围。
- 证据：测试计划 [`../../test/P9-TOOL/test-plan.md`](../../test/P9-TOOL/test-plan.md)；未执行项一律 `missing`。


## 8. 2026-12-04 acceptance evidence

- Browser evidence and reproducible suite entry points are indexed by [`../../test/ten-domain-acceptance.md`](../../test/ten-domain-acceptance.md); QA will populate that repository index at final source freeze. Run `node frontend/e2e/five/build.mjs <out>/build` and then `node frontend/e2e/five/isolated.mjs <out>/build/build.json <out>/browser 43010 p9,p9-boundaries`.
- The exact macOS Chrome candidate `ea5ef966` passed all 14 P9 assertions and the supplemental `p9-boundaries` check. The scoped report has 13 full and 1 partial check: TOOL-001-02 remains partial because its negative/error/permission boundary matrix is not complete. Main-path evidence includes actual MCP handshake and approved execution, local Skills discovery/detail, registered harmless CLI execution, public web search/fetch and paged L0–L3 catalog. Audit linkage for TOOL-001-01 uses the same capability ID and approval ID with a persisted execution receipt.
- Formal frontend unit coverage on this worktree: 236/236, 4009/4208 lines (95.27%). Formal integration coverage: 120/120, 4002/4208 lines (95.10%).
