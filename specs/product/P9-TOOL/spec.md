# P9 · 工具与能力（产品域 Spec）

状态：**active**（产品域 spec；实现状态逐项标注，不把接口存在当产品完成）
> 产品域：`P9`；技术域码：`TOOL`；ID 规则见 [`../../../docs/product/ID-SPEC.md`](../../../docs/product/ID-SPEC.md)。
> 对应测试计划：[`../../test/P9-TOOL/test-plan.md`](../../test/P9-TOOL/test-plan.md)；功能树：[`../../../docs/product/TREE.md`](../../../docs/product/TREE.md)；追溯：[TRACEABILITY.md](../../../docs/product/TRACEABILITY.md)。

## 1. 目标

把“工具与能力”从零散接口/旧 FE 规格收敛成可验收的产品能力：明确场景、行为、AC 与实现状态；**未实现的能力标 `unimplemented`，不得写成已完成**。

本域覆盖 7 个 L3 功能点：implemented 7、partial 0、unimplemented 0。14 条产品 AC 已在独立 Chrome 场景全部 full；产品实现状态与追溯产物齐备度分开统计，见 §8。

## 2. 非目标

- 不在本 spec 定义具体组件视觉与代码结构；组件契约见 `specs/COMP-*`，变更开发 spec 见 `specs/changes/<CHG>/`。
- 不把后端路由/数据库表存在等同于用户可用；没有入口或没有证据的能力最多算 `partial`。
- 不为本域每个功能点新建独立 spec；功能点在本文档内以 PRD 章节维护。
- 产品组件契约见 [`../../COMP-system-console/spec.md`](../../COMP-system-console/spec.md)；组件测试契约见 [`../../COMP-system-console/test-plan.md`](../../COMP-system-console/test-plan.md)。
- 本文件记录本域产品行为与当前证据；开发契约及组件落点由 CHG 与 COMP 文件维护。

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
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P9-TOOL](../../changes/CHG-LEGACY-P9-TOOL/spec.md)；前端/后端/组件契约见 CHANGE 与 [COMP-system-console](../../COMP-system-console/spec.md)；任务卡见 CHANGE 的 `tasks.md` 和 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：工具运行时/审计后端存在；无前端能力视图。
- 当前结果：工具目录、启停、能力执行、approval ID、持久回执和审计关联已验证；空/加载/HTTP 失败、真实权限拒绝、重试恢复与无重复副作用均由 AC-TOOL-001-02 覆盖。14/14 AC 与产物追溯情况见 §8。
- 目标行为：系统在“工具与能力 / 工具运行时”中提供“工具注册·执行·审计”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-TOOL-001-01` 主路径：用户能完成“工具注册·执行·审计”并看到一致结果；状态与关联数据不互相矛盾。判定=按目标行为真机走查并留截图；脚本=`frontend/e2e/five/p9.mjs` 对应 AC ID，结果见 §8。
  - `AC-TOOL-001-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=按目标行为真机走查并留截图；脚本=`frontend/e2e/five/p9.mjs` 对应 AC ID，结果见 §8。

#### PRD-TOOL-002 · 权限·审批·沙盒
<a id="prd-tool-002"></a>

- 优先级：P0
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P9-TOOL](../../changes/CHG-LEGACY-P9-TOOL/spec.md)；开发 [M9](../../../docs/m9-contract.md)；组件 [COMP-system-console](../../COMP-system-console/spec.md)；任务卡 [P9 当前任务](../../changes/CHG-LEGACY-P9-TOOL/tasks.md)
- 落地前差距（历史审计）：后端有权限/审批；越权/拒绝路径无系统化测试。
- 当前结果：权限策略持久化、真实请求拒绝、审批通过与审计回读已覆盖；失败与权限边界按对应 AC 验收，见 [test-plan](../../test/P9-TOOL/test-plan.md)。
- 目标行为：系统在“工具与能力 / 工具运行时”中提供“权限·审批·沙盒”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-TOOL-002-01` 主路径：用户能完成“权限·审批·沙盒”并看到一致结果；状态与关联数据不互相矛盾。判定=按目标行为真机走查并留截图；脚本=`frontend/e2e/five/p9.mjs` 对应 AC ID，结果见 §8。
  - `AC-TOOL-002-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=按目标行为真机走查并留截图；脚本=`frontend/e2e/five/p9.mjs` 对应 AC ID，结果见 §8。

### 4.2 L2 · Skills 与 CLI

#### PRD-TOOL-003 · Skills 发现与加载
<a id="prd-tool-003"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P9-TOOL](../../changes/CHG-LEGACY-P9-TOOL/spec.md)；开发 [M20](../../../docs/m20-contract.md)；组件 [COMP-system-console](../../COMP-system-console/spec.md)；任务卡 [P9 当前任务](../../changes/CHG-LEGACY-P9-TOOL/tasks.md)
- 落地前差距（历史审计）：只有 docs/process/skills 文档；运行时发现/加载未实现。
- 当前结果：Skills 的真实本机扫描、启用/停用、L3 内容读回和不可用原因已通过主路径与边界 AC；见 [P9 测试计划](../../test/P9-TOOL/test-plan.md#tc-p9-003)。
- 目标行为：系统在“工具与能力 / Skills 与 CLI”中提供“Skills 发现与加载”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-TOOL-003-01` 主路径：用户能完成“Skills 发现与加载”并看到一致结果；状态与关联数据不互相矛盾。判定=按目标行为真机走查并留截图；脚本=`frontend/e2e/five/p9.mjs` 对应 AC ID，结果见 §8。
  - `AC-TOOL-003-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=按目标行为真机走查并留截图；脚本=`frontend/e2e/five/p9.mjs` 对应 AC ID，结果见 §8。

#### PRD-TOOL-005 · CLI 工具白名单
<a id="prd-tool-005"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P9-TOOL](../../changes/CHG-LEGACY-P9-TOOL/spec.md)；开发 [M20](../../../docs/m20-contract.md)；组件 [COMP-system-console](../../COMP-system-console/spec.md)；任务卡 [P9 当前任务](../../changes/CHG-LEGACY-P9-TOOL/tasks.md)
- 落地前差距（历史审计）：CLI 运行时存在；白名单/命令注入/超时无系统测试。
- 当前结果：注册无害 CLI 的真实执行、启停、审批和 sandbox 拒绝均有独立浏览器/本机服务证据，见 [test-plan](../../test/P9-TOOL/test-plan.md)。
- 目标行为：系统在“工具与能力 / Skills 与 CLI”中提供“CLI 工具白名单”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-TOOL-005-01` 主路径：用户能完成“CLI 工具白名单”并看到一致结果；状态与关联数据不互相矛盾。判定=按目标行为真机走查并留截图；脚本=`frontend/e2e/five/p9.mjs` 对应 AC ID，结果见 §8。
  - `AC-TOOL-005-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=按目标行为真机走查并留截图；脚本=`frontend/e2e/five/p9.mjs` 对应 AC ID，结果见 §8。

### 4.3 L2 · 外部能力

#### PRD-TOOL-004 · MCP 接入
<a id="prd-tool-004"></a>

- 优先级：P2
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P9-TOOL](../../changes/CHG-LEGACY-P9-TOOL/spec.md)；开发 [backend.md](../../changes/CHG-LEGACY-P9-TOOL/backend.md) / [frontend.md](../../changes/CHG-LEGACY-P9-TOOL/frontend.md)；组件 [COMP-system-console](../../COMP-system-console/spec.md)；任务卡 [P9 当前任务](../../changes/CHG-LEGACY-P9-TOOL/tasks.md)
- 落地前差距（历史审计）：未实现；无协议/安全验收。
- 当前结果：可信 stdio MCP 握手、工具发现、启停、真实审批执行和错误重试已由隔离服务与 Chrome 验收；见 [P9 测试计划](../../test/P9-TOOL/test-plan.md#tc-p9-005)。

- 目标行为：系统在“工具与能力 / 外部能力”中提供“MCP 接入”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-TOOL-004-01` 主路径：用户能完成“MCP 接入”并看到一致结果；状态与关联数据不互相矛盾。判定=按目标行为真机走查并留截图；脚本=`frontend/e2e/five/p9.mjs` 对应 AC ID，结果见 §8。
  - `AC-TOOL-004-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=按目标行为真机走查并留截图；脚本=`frontend/e2e/five/p9.mjs` 对应 AC ID，结果见 §8。

#### PRD-TOOL-006 · 联网搜索与抓取
<a id="prd-tool-006"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P9-TOOL](../../changes/CHG-LEGACY-P9-TOOL/spec.md)；开发 [M12](../../../docs/m12-contract.md)；组件 [COMP-system-console](../../COMP-system-console/spec.md)；任务卡 [P9 当前任务](../../changes/CHG-LEGACY-P9-TOOL/tasks.md)
- 落地前差距（历史审计）：SSRF/审批契约存在；真实网络失败/限流/引用无产品验收。
- 当前结果：经审批执行真实公网搜索/抓取；权限拒绝与失败恢复由隔离浏览器场景覆盖，见 [test-plan](../../test/P9-TOOL/test-plan.md)。
- 目标行为：系统在“工具与能力 / 外部能力”中提供“联网搜索与抓取”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-TOOL-006-01` 主路径：用户能完成“联网搜索与抓取”并看到一致结果；状态与关联数据不互相矛盾。判定=按目标行为真机走查并留截图；脚本=`frontend/e2e/five/p9.mjs` 对应 AC ID，结果见 §8。
  - `AC-TOOL-006-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=按目标行为真机走查并留截图；脚本=`frontend/e2e/five/p9.mjs` 对应 AC ID，结果见 §8。

### 4.4 L2 · 能力目录

#### PRD-TOOL-007 · 能力目录 L0–L3
<a id="prd-tool-007"></a>

- 优先级：P2
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P9-TOOL](../../changes/CHG-LEGACY-P9-TOOL/spec.md)；开发 [backend.md](../../changes/CHG-LEGACY-P9-TOOL/backend.md) / [frontend.md](../../changes/CHG-LEGACY-P9-TOOL/frontend.md)；组件 [COMP-system-console](../../COMP-system-console/spec.md)；任务卡 [P9 当前任务](../../changes/CHG-LEGACY-P9-TOOL/tasks.md)
- 落地前差距（历史审计）：docs/product/capability-catalog 只有目录草案；无实现、无测试。
- 当前结果：能力目录 L0–L3、分页、schema/Skill 详情、空结果、失败恢复和不可用节点状态均有真实数据与 UI 证据；见 [P9 测试计划](../../test/P9-TOOL/test-plan.md#tc-p9-007)。

- 目标行为：系统在“工具与能力 / 能力目录”中提供“能力目录 L0–L3”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-TOOL-007-01` 主路径：用户能完成“能力目录 L0–L3”并看到一致结果；状态与关联数据不互相矛盾。判定=按目标行为真机走查并留截图；脚本=`frontend/e2e/five/p9.mjs` 对应 AC ID，结果见 §8。
  - `AC-TOOL-007-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=按目标行为真机走查并留截图；脚本=`frontend/e2e/five/p9.mjs` 对应 AC ID，结果见 §8。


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
| `PRD-TOOL-001` | 工具注册·执行·审计 | `implemented` | 工具注册、真实执行、失败/权限拒绝恢复与持久审计均有 AC 证据。 |
| `PRD-TOOL-002` | 权限·审批·沙盒 | `implemented` | 权限策略保存、服务端拒绝、审批通过/拒绝及回读已验证。 |
| `PRD-TOOL-003` | Skills 发现与加载 | `implemented` | 本地 Skills 扫描、启用、详情内容与不可用项均有真实状态证据。 |
| `PRD-TOOL-004` | MCP 接入 | `implemented` | 可信本机 MCP stdio 握手、启停、工具调用、审批和结果回读已验证。 |
| `PRD-TOOL-005` | CLI 工具白名单 | `implemented` | 注册无害 CLI 实际执行、授权/拒绝与 sandbox 权限边界已验证。 |
| `PRD-TOOL-006` | 联网搜索与抓取 | `implemented` | 经审批真实公网搜索/抓取与禁止审批策略拒绝已验证。 |
| `PRD-TOOL-007` | 能力目录 L0–L3 | `implemented` | L0–L3 节点、分页、L3 schema/content、空/失败加载状态已验证。 |

**未实现项（unimplemented）**：无。

> 说明：`implemented` 只表示“有验收/可运行实现”的现状摘要；不等于本 spec 的 AC 已全部重跑。所有执行证据见测试计划的“当前证据”列。

## 7. 依赖、风险与待确认

- 依赖：`TOOL` 的能力必须与现有 FE/COMP/契约一致；冲突时以本 spec 的产品行为为准，并开变更包修正。
- 风险：旧 `docs/tasks/frontend.md` 与后端能力面不一致；本 spec 不把“后端有接口”当“前端可用”。
- 交付矩阵：7/7 PRD 实现；14/14 AC 当前独立 Chrome 检查 full。各 PRD 的六类产物链与 TEST/执行证据分开核对，详见 §8；冻结候选跨平台结果由 QA 验收索引记录。
- 证据：测试计划 [`../../test/P9-TOOL/test-plan.md`](../../test/P9-TOOL/test-plan.md)；未执行项一律 `missing`。


## 8. 2026-12-04 当前交付、追溯与验收

### 产品实现状态

| PRD | 状态 | 实现落点 |
|---|---|---|
| `PRD-TOOL-001` | `implemented` | `ToolsCapabilities` 能力注册/运行、审批结果及审计读回 |
| `PRD-TOOL-002` | `implemented` | `SettingsAndSystem` 权限策略；`ToolsCapabilities` 待审批与服务端决策 |
| `PRD-TOOL-003` | `implemented` | `ToolsCapabilities` Skill 发现、启停与 L3 内容 |
| `PRD-TOOL-004` | `implemented` | `ToolsCapabilities` MCP 配置、连接检查与工具调用 |
| `PRD-TOOL-005` | `implemented` | `ToolsCapabilities` CLI 注册/启停/运行及 sandbox 拒绝 |
| `PRD-TOOL-006` | `implemented` | `ToolsCapabilities` 联网搜索与抓取执行及审批 |
| `PRD-TOOL-007` | `implemented` | `ToolsCapabilities` L0–L3 目录、分页与详情 |

实现落点为 [`ToolsCapabilities`](../../COMP-system-console/spec.md) 与 [`SettingsAndSystem`](../../COMP-system-console/spec.md)；本域实现状态为 7/7。下表独立报告 AC 执行结果。

### 六类产品产物追溯（与 AC 执行分列）

六类产物按逐 PRD 路径核对：产品 spec、CHANGE、前端契约、后端契约、适用的 COMP 契约、任务卡。TEST 与独立执行证据单列，不替代产物检查。

| PRD | 产品 spec | CHANGE | 前端契约 | 后端契约 | COMP | 任务卡 | TEST / 独立证据 |
|---|---|---|---|---|---|---|---|
| `PRD-TOOL-001` | 本文件 §4.1 | [CHG](../../changes/CHG-LEGACY-P9-TOOL/spec.md) | [frontend.md](../../changes/CHG-LEGACY-P9-TOOL/frontend.md) | [backend.md](../../changes/CHG-LEGACY-P9-TOOL/backend.md) | [SystemConsole](../../COMP-system-console/spec.md) | [tasks.md](../../changes/CHG-LEGACY-P9-TOOL/tasks.md) | [TC-P9-001](../../test/P9-TOOL/test-plan.md#tc-p9-001) · full |
| `PRD-TOOL-002` | 本文件 §4.1 | [CHG](../../changes/CHG-LEGACY-P9-TOOL/spec.md) | [frontend.md](../../changes/CHG-LEGACY-P9-TOOL/frontend.md) | [backend.md](../../changes/CHG-LEGACY-P9-TOOL/backend.md) | [SystemConsole](../../COMP-system-console/spec.md) | [tasks.md](../../changes/CHG-LEGACY-P9-TOOL/tasks.md) | [TC-P9-002](../../test/P9-TOOL/test-plan.md#tc-p9-002) · full |
| `PRD-TOOL-003` | 本文件 §4.2 | [CHG](../../changes/CHG-LEGACY-P9-TOOL/spec.md) | [frontend.md](../../changes/CHG-LEGACY-P9-TOOL/frontend.md) | [backend.md](../../changes/CHG-LEGACY-P9-TOOL/backend.md) | [SystemConsole](../../COMP-system-console/spec.md) | [tasks.md](../../changes/CHG-LEGACY-P9-TOOL/tasks.md) | [TC-P9-003](../../test/P9-TOOL/test-plan.md#tc-p9-003) · full |
| `PRD-TOOL-004` | 本文件 §4.3 | [CHG](../../changes/CHG-LEGACY-P9-TOOL/spec.md) | [frontend.md](../../changes/CHG-LEGACY-P9-TOOL/frontend.md) | [backend.md](../../changes/CHG-LEGACY-P9-TOOL/backend.md) | [SystemConsole](../../COMP-system-console/spec.md) | [tasks.md](../../changes/CHG-LEGACY-P9-TOOL/tasks.md) | [TC-P9-005](../../test/P9-TOOL/test-plan.md#tc-p9-005) · full |
| `PRD-TOOL-005` | 本文件 §4.2 | [CHG](../../changes/CHG-LEGACY-P9-TOOL/spec.md) | [frontend.md](../../changes/CHG-LEGACY-P9-TOOL/frontend.md) | [backend.md](../../changes/CHG-LEGACY-P9-TOOL/backend.md) | [SystemConsole](../../COMP-system-console/spec.md) | [tasks.md](../../changes/CHG-LEGACY-P9-TOOL/tasks.md) | [TC-P9-004](../../test/P9-TOOL/test-plan.md#tc-p9-004) · full |
| `PRD-TOOL-006` | 本文件 §4.3 | [CHG](../../changes/CHG-LEGACY-P9-TOOL/spec.md) | [frontend.md](../../changes/CHG-LEGACY-P9-TOOL/frontend.md) | [backend.md](../../changes/CHG-LEGACY-P9-TOOL/backend.md) | [SystemConsole](../../COMP-system-console/spec.md) | [tasks.md](../../changes/CHG-LEGACY-P9-TOOL/tasks.md) | [TC-P9-006](../../test/P9-TOOL/test-plan.md#tc-p9-006) · full |
| `PRD-TOOL-007` | 本文件 §4.4 | [CHG](../../changes/CHG-LEGACY-P9-TOOL/spec.md) | [frontend.md](../../changes/CHG-LEGACY-P9-TOOL/frontend.md) | [backend.md](../../changes/CHG-LEGACY-P9-TOOL/backend.md) | [SystemConsole](../../COMP-system-console/spec.md) | [tasks.md](../../changes/CHG-LEGACY-P9-TOOL/tasks.md) | [TC-P9-007](../../test/P9-TOOL/test-plan.md#tc-p9-007) · full |

All seven rows have each applicable artifact; TEST and execution evidence are listed separately. Product implementation is 7/7; execution is 14/14 full. The frozen candidate's cross-platform results and raw evidence are indexed in [`ten-domain-acceptance.md`](../../test/ten-domain-acceptance.md); the only whole-site Windows failure on that candidate is the P1 dependency-start SLO.

### AC → E2E map

| PRD | AC | Isolated Chrome scenario | Result |
|---|---|---|---|
| TOOL-001 | `AC-TOOL-001-01` | `frontend/e2e/five/p9.mjs` · same capability/approval ID execution + receipt + audit | full |
| TOOL-001 | `AC-TOOL-001-02` | `frontend/e2e/five/p9.mjs` · empty/loading/500/403/retry, real `never` refusal and `ask` replay | full |
| TOOL-002 | `AC-TOOL-002-01/02` | `frontend/e2e/five/p9.mjs` | full / full |
| TOOL-003 | `AC-TOOL-003-01/02` | `frontend/e2e/five/p9.mjs` | full / full |
| TOOL-004 | `AC-TOOL-004-01/02` | `frontend/e2e/five/p9.mjs` | full / full |
| TOOL-005 | `AC-TOOL-005-01/02` | `frontend/e2e/five/p9.mjs` | full / full |
| TOOL-006 | `AC-TOOL-006-01/02` | `frontend/e2e/five/p9.mjs` | full / full |
| TOOL-007 | `AC-TOOL-007-01/02` | `frontend/e2e/five/p9.mjs` | full / full |

验收基线：冻结源码提交 `1a8c67c2fab14108fa708358ed0d0d02a5739f9c`；P9 独立 Chrome 与 Windows 场景 14/14 full，AC-TOOL-001-02 含 8 张截图。最终跨域原件和可复现位置见 [`ten-domain-acceptance.md`](../../test/ten-domain-acceptance.md)。此前候选 `ec2a429f2d6375a556831676b1521904ec9b054f` 的报告 [`p9-runtime-header-refresh.k8B0P9`](../../../../验收记录/司墨后五域-20261203/qa/p9-runtime-header-refresh.k8B0P9/browser/p9/report.json) 保留为历史交叉验证。

历史形式覆盖快照（2026-12-03，source `4e6ba48`）：Vitest unit 237/237，4060/4266 行（95.17%）；integration 121/121，4058/4266 行（95.12%）。此快照不代表当前 source 的覆盖率。
