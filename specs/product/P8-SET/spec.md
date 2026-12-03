# P8 · 设置与系统（产品域 Spec）

状态：**active**（产品域 spec；实现状态逐项标注，不把接口存在当产品完成）
> 产品域：`P8`；技术域码：`SET`、`SYS`；ID 规则见 [`../../../docs/product/ID-SPEC.md`](../../../docs/product/ID-SPEC.md)。
> 对应测试计划：[`../../test/P8-SET/test-plan.md`](../../test/P8-SET/test-plan.md)；功能树：[`../../../docs/product/TREE.md`](../../../docs/product/TREE.md)；追溯：[TRACEABILITY.md](../../../docs/product/TRACEABILITY.md)。

## 1. 目标

把“设置与系统”从零散接口/旧 FE 规格收敛成可验收的产品能力：明确场景、行为、AC 与实现状态；**未实现的能力标 `unimplemented`，不得写成已完成**。

本域覆盖 12 个 L3 功能点：implemented 3、partial 9、unimplemented 0。当前运行功能均已有入口；是否标为完整仍按 AC 证据逐项判定。

## 2. 非目标

- 不在本 spec 定义具体组件视觉与代码结构；组件契约见 `specs/COMP-*`，变更开发 spec 见 `specs/changes/<CHG>/`。
- 不把后端路由/数据库表存在等同于用户可用；没有入口或没有证据的能力最多算 `partial`。
- 不为本域每个功能点新建独立 spec；功能点在本文档内以 PRD 章节维护。
- 不在本轮修改代码、测试或部署。

## 3. 场景

- S1 模型与权限：用户从设置与系统入口完成模型与权限相关任务；正常、空、加载、错误与权限不足都必须有可见结果。
- S2 外观与快捷键：用户从设置与系统入口完成外观与快捷键相关任务；正常、空、加载、错误与权限不足都必须有可见结果。
- S3 数据与能力：用户从设置与系统入口完成数据与能力相关任务；正常、空、加载、错误与权限不足都必须有可见结果。
- S4 安全与备份：用户从设置与系统入口完成安全与备份相关任务；正常、空、加载、错误与权限不足都必须有可见结果。
- S5 运维与安装：用户从设置与系统入口完成运维与安装相关任务；正常、空、加载、错误与权限不足都必须有可见结果。

## 4. 功能点与需求

> 每个功能点包含：PRD、优先级、实现状态、落地前差距、目标行为、AC。目标行为是**产品要求**，不是“已经实现”的声明。

### 4.1 L2 · 模型与权限

#### PRD-SET-001 · 模型与 Provider
<a id="prd-set-001"></a>

- 优先级：P0
- 实现状态：`partial`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M2](../../../docs/m2-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：配置文档存在；前端无设置页，模型切换/只读边界未产品化。
- 当前剩余缺口：已有部分测试证据（见 [test-plan](../../test/P8-SET/test-plan.md) 的 pass/partial）；产品 AC 全量、异常/权限/真实数据未齐；部分项仍缺产品确认。
- 目标行为：系统在“设置与系统 / 模型与权限”中提供“模型与 Provider”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SET-001-01` 主路径：用户能完成“模型与 Provider”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SET-001-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

#### PRD-SET-002 · 权限·沙盒·审批
<a id="prd-set-002"></a>

- 优先级：P0
- 实现状态：`partial`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M9](../../../docs/m9-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：权限/审批后端存在；无统一设置入口与 fail-closed 验收。
- 当前剩余缺口：已有部分测试证据（见 [test-plan](../../test/P8-SET/test-plan.md) 的 pass/partial）；产品 AC 全量、异常/权限/真实数据未齐；部分项仍缺产品确认。
- 目标行为：系统在“设置与系统 / 模型与权限”中提供“权限·沙盒·审批”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SET-002-01` 主路径：用户能完成“权限·沙盒·审批”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SET-002-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

### 4.2 L2 · 外观与快捷键

#### PRD-SET-003 · 外观·主题·语言
<a id="prd-set-003"></a>

- 优先级：P2
- 实现状态：`partial`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 —；组件 —；任务卡 [前端任务](../../../docs/tasks/frontend.md)
- 落地前差距（历史审计）：未实现；当前只有浅色暖纸基线，无主题/语言设置。
- 当前剩余缺口：主路径已有真实浏览器验证；异常、空态与返回恢复的全组合还不齐，按 AC 保持 partial。

- 目标行为：系统在“设置与系统 / 外观与快捷键”中提供“外观·主题·语言”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SET-003-01` 主路径：用户能完成“外观·主题·语言”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SET-003-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

#### PRD-SET-005 · 快捷键·关于·版本
<a id="prd-set-005"></a>

- 优先级：P2
- 实现状态：`partial`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 —；组件 —；任务卡 [前端任务](../../../docs/tasks/frontend.md)
- 落地前差距（历史审计）：未实现；无快捷键帮助/关于页。
- 当前剩余缺口：主路径已有真实浏览器验证；异常、空态与返回恢复的全组合还不齐，按 AC 保持 partial。

- 目标行为：系统在“设置与系统 / 外观与快捷键”中提供“快捷键·关于·版本”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SET-005-01` 主路径：用户能完成“快捷键·关于·版本”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SET-005-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

### 4.3 L2 · 数据与能力

#### PRD-SET-004 · 数据目录·备份·恢复
<a id="prd-set-004"></a>

- 优先级：P1
- 实现状态：`partial`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M1](../../../docs/m1-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：部署文档有备份/恢复流程；产品入口与恢复演练未验证。
- 当前剩余缺口：已有部分测试证据（见 [test-plan](../../test/P8-SET/test-plan.md) 的 pass/partial）；产品 AC 全量、异常/权限/真实数据未齐；部分项仍缺产品确认。
- 目标行为：系统在“设置与系统 / 数据与能力”中提供“数据目录·备份·恢复”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SET-004-01` 主路径：用户能完成“数据目录·备份·恢复”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SET-004-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

#### PRD-SET-006 · 能力管理（MCP/CLI/Skills/目录）
<a id="prd-set-006"></a>

- 优先级：P2
- 实现状态：`partial`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M9](../../../docs/m9-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：P2 backlog；无实现、无测试。
- 当前剩余缺口：主路径已有真实浏览器验证；异常、空态与返回恢复的全组合还不齐，按 AC 保持 partial。

- 目标行为：系统在“设置与系统 / 数据与能力”中提供“能力管理（MCP/CLI/Skills/目录）”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SET-006-01` 主路径：用户能完成“能力管理（MCP/CLI/Skills/目录）”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SET-006-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

### 4.4 L2 · 安全与备份

#### PRD-SYS-001 · 本地单用户与鉴权边界
<a id="prd-sys-001"></a>

- 优先级：P0
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M1](../../../docs/m1-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：本地单用户假设存在；远程/多用户边界未产品化、无安全测试。
- 当前剩余缺口：已有部分测试证据（见 [test-plan](../../test/P8-SET/test-plan.md) 的 pass/partial）；产品 AC 全量、异常/权限/真实数据未齐；部分项仍缺产品确认。
- 目标行为：系统在“设置与系统 / 安全与备份”中提供“本地单用户与鉴权边界”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SYS-001-01` 主路径：用户能完成“本地单用户与鉴权边界”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SYS-001-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

#### PRD-SYS-002 · 权限 fail-closed
<a id="prd-sys-002"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M9](../../../docs/m9-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：审批/权限后端存在；默认拒绝/异常路径无系统化验收。
- 当前剩余缺口：已有部分测试证据（见 [test-plan](../../test/P8-SET/test-plan.md) 的 pass/partial）；产品 AC 全量、异常/权限/真实数据未齐；部分项仍缺产品确认。
- 目标行为：系统在“设置与系统 / 安全与备份”中提供“权限 fail-closed”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SYS-002-01` 主路径：用户能完成“权限 fail-closed”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SYS-002-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

#### PRD-SYS-004 · 数据备份·迁移·回滚
<a id="prd-sys-004"></a>

- 优先级：P0
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M1](../../../docs/m1-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：部署文档有流程；恢复演练/回滚验证未系统化。
- 当前剩余缺口：已有部分测试证据（见 [test-plan](../../test/P8-SET/test-plan.md) 的 pass/partial）；产品 AC 全量、异常/权限/真实数据未齐；部分项仍缺产品确认。
- 目标行为：系统在“设置与系统 / 安全与备份”中提供“数据备份·迁移·回滚”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SYS-004-01` 主路径：用户能完成“数据备份·迁移·回滚”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SYS-004-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

### 4.5 L2 · 运维与安装

#### PRD-SYS-003 · 健康检查与运行时状态
<a id="prd-sys-003"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M1](../../../docs/m1-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：接口存在；无域测试计划。
- 当前剩余缺口：已有部分测试证据（见 [test-plan](../../test/P8-SET/test-plan.md) 的 pass/partial）；产品 AC 全量、异常/权限/真实数据未齐；部分项仍缺产品确认。
- 目标行为：系统在“设置与系统 / 运维与安装”中提供“健康检查与运行时状态”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SYS-003-01` 主路径：用户能完成“健康检查与运行时状态”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SYS-003-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

#### PRD-SYS-005 · 日志与审计
<a id="prd-sys-005"></a>

- 优先级：P1
- 实现状态：`partial`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M9](../../../docs/m9-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：日志存在；审计事件覆盖/敏感信息脱敏未验收。
- 当前剩余缺口：已有部分测试证据（见 [test-plan](../../test/P8-SET/test-plan.md) 的 pass/partial）；产品 AC 全量、异常/权限/真实数据未齐；部分项仍缺产品确认。
- 目标行为：系统在“设置与系统 / 运维与安装”中提供“日志与审计”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SYS-005-01` 主路径：用户能完成“日志与审计”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SYS-005-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。

#### PRD-SYS-006 · 安装·升级·便携包
<a id="prd-sys-006"></a>

- 优先级：P1
- 实现状态：`partial`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M1](../../../docs/m1-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：部署文档/便携包存在；升级回滚/多平台未产品化。
- 当前剩余缺口：已有部分测试证据（见 [test-plan](../../test/P8-SET/test-plan.md) 的 pass/partial）；产品 AC 全量、异常/权限/真实数据未齐；部分项仍缺产品确认。
- 目标行为：系统在“设置与系统 / 运维与安装”中提供“安装·升级·便携包”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SYS-006-01` 主路径：用户能完成“安装·升级·便携包”并看到一致结果；状态与关联数据不互相矛盾。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。
  - `AC-SYS-006-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=`人工:按目标行为走查并留截图`；脚本=N/A：scripts/ac 未建，按人工判据执行。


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
| `PRD-SET-001` | 模型与 Provider | `partial` | 部分；配置文档存在；前端无设置页，模型切换/只读边界未产品化。 |
| `PRD-SET-002` | 权限·沙盒·审批 | `partial` | 部分；权限/审批后端存在；无统一设置入口与 fail-closed 验收。 |
| `PRD-SET-003` | 外观·主题·语言 | `partial` | 中英文导航与主要设置文案、主题即时应用和浏览器重载恢复已验证；聊天/工作台正文语言及全域边界仍未全覆盖。 |
| `PRD-SET-005` | 快捷键·关于·版本 | `partial` | 快捷键说明、焦点快捷键和 Esc 停止流已验证；非设置域文案覆盖范围有限。 |
| `PRD-SET-004` | 数据目录·备份·恢复 | `partial` | 部分；部署文档有备份/恢复流程；产品入口与恢复演练未验证。 |
| `PRD-SET-006` | 能力管理（MCP/CLI/Skills/目录） | `partial` | 数据与能力页提供可点击工具管理入口；各能力的入口异常与恢复仍按对应 P9 AC 记录。 |
| `PRD-SYS-001` | 本地单用户与鉴权边界 | `implemented` | 部分；本地单用户假设存在；远程/多用户边界未产品化、无安全测试。 |
| `PRD-SYS-002` | 权限 fail-closed | `implemented` | 部分；审批/权限后端存在；默认拒绝/异常路径无系统化验收。 |
| `PRD-SYS-004` | 数据备份·迁移·回滚 | `implemented` | 部分；部署文档有流程；恢复演练/回滚验证未系统化。 |
| `PRD-SYS-003` | 健康检查与运行时状态 | `implemented` | 已实现；接口存在；无域测试计划。 |
| `PRD-SYS-005` | 日志与审计 | `partial` | 部分；日志存在；审计事件覆盖/敏感信息脱敏未验收。 |
| `PRD-SYS-006` | 安装·升级·便携包 | `partial` | 部分；部署文档/便携包存在；升级回滚/多平台未产品化。 |

**未实现项（unimplemented）**：无。仍为 partial 的功能不得视为 AC 全覆盖。

> 说明：`implemented` 只表示“有验收/可运行实现”的现状摘要；不等于本 spec 的 AC 已全部重跑。所有执行证据见测试计划的“当前证据”列。

## 7. 依赖、风险与待确认

- 依赖：`SET`、`SYS` 的能力必须与现有 FE/COMP/契约一致；冲突时以本 spec 的产品行为为准，并开变更包修正。
- 风险：旧 `docs/tasks/frontend.md` 与后端能力面不一致；本 spec 不把“后端有接口”当“前端可用”。
- 待确认：剩余异常态、全域本地化覆盖及非本机平台安装错误恢复的验收范围。
- 证据：测试计划 [`../../test/P8-SET/test-plan.md`](../../test/P8-SET/test-plan.md)；未执行项一律 `missing`。


## 8. 2026-12-04 acceptance evidence

- User-facing implementation and fresh browser evidence are indexed by [`../../test/ten-domain-acceptance.md`](../../test/ten-domain-acceptance.md); this repository link will be populated by QA at final source freeze. Reproduce browser suites with `node frontend/e2e/five/build.mjs <out>/build` followed by `node frontend/e2e/five/isolated.mjs <out>/build/build.json <out>/browser 43010 p8,p8-entry,p8-boundaries`.
- The exact macOS Chrome candidate `52caf000` passed the 24 P8 checks; scoped results were 10 full and 14 partial. Supplemental `p8-entry` passed 2/2 and promoted SET-005-01 and SET-006-01 to full. `p8-boundaries` passed 4/4 and promoted SYS-001-02, SYS-002-02, SYS-004-02, and SYS-006-02 to full. The resulting unique AC state is 16 full / 8 partial; SET-004-01, SET-006-02 and SYS-006-01 remain partial where the exact user-visible or same-candidate platform evidence is incomplete.
- The Linux Node 22.23.5 run for `SystemConsole.integration.test.tsx` passed 10/10, including the backup and portable-package download feedback assertions.
- Frontend formal coverage on this worktree: unit 236/236, 4009/4208 lines (95.27%); integration 120/120, 4002/4208 lines (95.10%).
