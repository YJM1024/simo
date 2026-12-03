# P8 · 设置与系统（产品域 Spec）

状态：**active**（产品域 spec；实现状态逐项标注，不把接口存在当产品完成）
> 产品域：`P8`；技术域码：`SET`、`SYS`；ID 规则见 [`../../../docs/product/ID-SPEC.md`](../../../docs/product/ID-SPEC.md)。
> 对应测试计划：[`../../test/P8-SET/test-plan.md`](../../test/P8-SET/test-plan.md)；功能树：[`../../../docs/product/TREE.md`](../../../docs/product/TREE.md)；追溯：[TRACEABILITY.md](../../../docs/product/TRACEABILITY.md)。

## 1. 目标

把“设置与系统”从零散接口/旧 FE 规格收敛成可验收的产品能力：明确场景、行为、AC 与实现状态；**未实现的能力标 `unimplemented`，不得写成已完成**。

本域覆盖 12 个 L3 功能点：implemented 12、partial 0、unimplemented 0。功能实现状态与 AC 覆盖状态分开记录；截至候选 `cd23708` 的 24 条 AC 中，23 条 full、`AC-SYS-006-01` partial（Windows 原生安装/升级/回退尚无同候选实机证据）。

## 2. 非目标

- 不在本 spec 定义具体组件视觉与代码结构；组件契约见 `specs/COMP-*`，变更开发 spec 见 `specs/changes/<CHG>/`。
- 不把后端路由/数据库表存在等同于用户可用；没有入口或没有证据的能力最多算 `partial`。
- 不为本域每个功能点新建独立 spec；功能点在本文档内以 PRD 章节维护。
- 本文件记录当前产品能力及证据状态；历史变更包仍保留其当时范围，不替代当前验收矩阵。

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
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M2](../../../docs/m2-contract.md)；组件 [SystemConsole](../../COMP-system-console/spec.md)；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：配置文档存在；前端无设置页，模型切换/只读边界未产品化。
- 当前覆盖：主路径和空响应/加载/失败/403/重试均有 Chrome 证据；AC 覆盖状态见测试计划。模型变更在重启后实际生效。
- 目标行为：系统在“设置与系统 / 模型与权限”中提供“模型与 Provider”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SET-001-01` 主路径：用户能完成“模型与 Provider”并看到一致结果；状态与关联数据不互相矛盾。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。
  - `AC-SET-001-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。

#### PRD-SET-002 · 权限·沙盒·审批
<a id="prd-set-002"></a>

- 优先级：P0
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M9](../../../docs/m9-contract.md)；组件 [SystemConsole](../../COMP-system-console/spec.md)；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：权限/审批后端存在；无统一设置入口与 fail-closed 验收。
- 当前覆盖：主路径、作用域权限保存、权限拒绝、空/错误/403 与重试均有真实浏览器/服务证据；详细 AC 状态见测试计划。
- 目标行为：系统在“设置与系统 / 模型与权限”中提供“权限·沙盒·审批”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SET-002-01` 主路径：用户能完成“权限·沙盒·审批”并看到一致结果；状态与关联数据不互相矛盾。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。
  - `AC-SET-002-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。

### 4.2 L2 · 外观与快捷键

#### PRD-SET-003 · 外观·主题·语言
<a id="prd-set-003"></a>

- 优先级：P2
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 —；组件 [SystemConsole](../../COMP-system-console/spec.md)；任务卡 [前端任务](../../../docs/tasks/frontend.md)
- 落地前差距（历史审计）：未实现；当前只有浅色暖纸基线，无主题/语言设置。
- 当前覆盖：中英文切换、跨主要域导航、用户草稿保留、主题即时应用与刷新持久化已实测；无偏好默认、初次加载和存储拒绝/重试已实测。未主张全站所有文案均已本地化。

- 目标行为：系统在“设置与系统 / 外观与快捷键”中提供“外观·主题·语言”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SET-003-01` 主路径：用户能完成“外观·主题·语言”并看到一致结果；状态与关联数据不互相矛盾。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。
  - `AC-SET-003-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。

#### PRD-SET-005 · 快捷键·关于·版本
<a id="prd-set-005"></a>

- 优先级：P2
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 —；组件 [SystemConsole](../../COMP-system-console/spec.md)；任务卡 [前端任务](../../../docs/tasks/frontend.md)
- 落地前差距（历史审计）：未实现；无快捷键帮助/关于页。
- 当前覆盖：快捷键说明、发送/换行、聚焦输入、Esc 停止真实流、版本信息加载及失败重试均有浏览器证据；状态见测试计划。

- 目标行为：系统在“设置与系统 / 外观与快捷键”中提供“快捷键·关于·版本”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SET-005-01` 主路径：用户能完成“快捷键·关于·版本”并看到一致结果；状态与关联数据不互相矛盾。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。
  - `AC-SET-005-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。

### 4.3 L2 · 数据与能力

#### PRD-SET-004 · 数据目录·备份·恢复
<a id="prd-set-004"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M1](../../../docs/m1-contract.md)；组件 [SystemConsole](../../COMP-system-console/spec.md)；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：部署文档有备份/恢复流程；产品入口与恢复演练未验证。
- 当前覆盖：备份列表、导入、下载与恢复 UI 有真机验证；进程重启后 SQLite/工作区文件恢复、回滚及迁移到新数据目录由同候选原生证据验证。
- 目标行为：系统在“设置与系统 / 数据与能力”中提供“数据目录·备份·恢复”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SET-004-01` 主路径：用户能完成“数据目录·备份·恢复”并看到一致结果；状态与关联数据不互相矛盾。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。
  - `AC-SET-004-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。

#### PRD-SET-006 · 能力管理（MCP/CLI/Skills/目录）
<a id="prd-set-006"></a>

- 优先级：P2
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M9](../../../docs/m9-contract.md)；组件 [SystemConsole](../../COMP-system-console/spec.md)；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：P2 backlog；无实现、无测试。
- 当前覆盖：设置页提供可达能力管理入口；MCP/CLI/Skills/目录管理真实主路径及空/加载/错误/403/重试见 P8/P9 浏览器套件及验收索引。

- 目标行为：系统在“设置与系统 / 数据与能力”中提供“能力管理（MCP/CLI/Skills/目录）”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SET-006-01` 主路径：用户能完成“能力管理（MCP/CLI/Skills/目录）”并看到一致结果；状态与关联数据不互相矛盾。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。
  - `AC-SET-006-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。

### 4.4 L2 · 安全与备份

#### PRD-SYS-001 · 本地单用户与鉴权边界
<a id="prd-sys-001"></a>

- 优先级：P0
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M1](../../../docs/m1-contract.md)；组件 [SystemConsole](../../COMP-system-console/spec.md)；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：本地单用户假设存在；远程/多用户边界未产品化、无安全测试。
- 当前覆盖：真实同候选浏览器验证本地访问、外部 Host/Origin 拒绝及 UI 错误恢复；AC-SYS-001-01/02 full。
- 目标行为：系统在“设置与系统 / 安全与备份”中提供“本地单用户与鉴权边界”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SYS-001-01` 主路径：用户能完成“本地单用户与鉴权边界”并看到一致结果；状态与关联数据不互相矛盾。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。
  - `AC-SYS-001-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。

#### PRD-SYS-002 · 权限 fail-closed
<a id="prd-sys-002"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M9](../../../docs/m9-contract.md)；组件 [SystemConsole](../../COMP-system-console/spec.md)；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：审批/权限后端存在；默认拒绝/异常路径无系统化验收。
- 当前覆盖：真实会话权限读写、审批拒绝、空/失败/403 时禁用旧权限及重试；AC-SYS-002-01/02 full。
- 目标行为：系统在“设置与系统 / 安全与备份”中提供“权限 fail-closed”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SYS-002-01` 主路径：用户能完成“权限 fail-closed”并看到一致结果；状态与关联数据不互相矛盾。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。
  - `AC-SYS-002-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。

#### PRD-SYS-004 · 数据备份·迁移·回滚
<a id="prd-sys-004"></a>

- 优先级：P0
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M1](../../../docs/m1-contract.md)；组件 [SystemConsole](../../COMP-system-console/spec.md)；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：部署文档有流程；恢复演练/回滚验证未系统化。
- 当前覆盖：同候选真实进程重启后恢复 SQLite 与工作区文件，并验证回滚和新数据目录导入；AC-SYS-004-01/02 full。
- 目标行为：系统在“设置与系统 / 安全与备份”中提供“数据备份·迁移·回滚”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SYS-004-01` 主路径：用户能完成“数据备份·迁移·回滚”并看到一致结果；状态与关联数据不互相矛盾。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。
  - `AC-SYS-004-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。

### 4.5 L2 · 运维与安装

#### PRD-SYS-003 · 健康检查与运行时状态
<a id="prd-sys-003"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M1](../../../docs/m1-contract.md)；组件 [SystemConsole](../../COMP-system-console/spec.md)；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：接口存在；无域测试计划。
- 当前覆盖：运行、健康、日志服务的加载、空值、失败、403 和重试均有真实浏览器证据，见测试计划。
- 目标行为：系统在“设置与系统 / 运维与安装”中提供“健康检查与运行时状态”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SYS-003-01` 主路径：用户能完成“健康检查与运行时状态”并看到一致结果；状态与关联数据不互相矛盾。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。
  - `AC-SYS-003-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。

#### PRD-SYS-005 · 日志与审计
<a id="prd-sys-005"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M9](../../../docs/m9-contract.md)；组件 [SystemConsole](../../COMP-system-console/spec.md)；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：日志存在；审计事件覆盖/敏感信息脱敏未验收。
- 当前覆盖：真实审计分页、持久事件、加载/空/失败/403 和重试均有同候选浏览器与服务证据，见测试计划。
- 目标行为：系统在“设置与系统 / 运维与安装”中提供“日志与审计”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SYS-005-01` 主路径：用户能完成“日志与审计”并看到一致结果；状态与关联数据不互相矛盾。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。
  - `AC-SYS-005-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。

#### PRD-SYS-006 · 安装·升级·便携包
<a id="prd-sys-006"></a>

- 优先级：P1
- 实现状态：`implemented`
- 关联：CHANGE [CHG-LEGACY-P8-SET](../../changes/CHG-LEGACY-P8-SET/spec.md)；开发 [M1](../../../docs/m1-contract.md)；组件 [SystemConsole](../../COMP-system-console/spec.md)；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：部署文档/便携包存在；升级回滚/多平台未产品化。
- 当前覆盖：非 Windows 原生生命周期的 UI 状态已覆盖，包括加载、可用/不可用和错误重试；AC-SYS-006-02 full。AC-SYS-006-01 仍 partial，缺同候选 Windows 原生安装、升级和回退实机闭环。
- 目标行为：系统在“设置与系统 / 运维与安装”中提供“安装·升级·便携包”的完整路径；入口可见、状态可辨、失败可恢复，空/加载/错误/权限不足不得静默或展示假数据。
- AC：
  - `AC-SYS-006-01` 主路径：用户能完成“安装·升级·便携包”并看到一致结果；状态与关联数据不互相矛盾。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。
  - `AC-SYS-006-02` 异常/边界：空数据、加载中、失败、权限不足至少各有可见反馈；重试/返回后不产生重复或脏数据。判定=依据同候选自动化与人工复核结果；用例见对应 TC-P8 条目及验收索引。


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
| `PRD-SET-001` | 模型与 Provider | `implemented` | 设置页显示应用中配置；修改后经重启实际生效。AC-SET-001-01/02 full。 |
| `PRD-SET-002` | 权限·沙盒·审批 | `implemented` | 读写绑定当前会话；拒绝、失败和重试可见。AC-SET-002-01/02 full。 |
| `PRD-SET-003` | 外观·主题·语言 | `implemented` | 中英文主要产品操作、主题切换及刷新恢复可用；未声称所有动态/用户内容都翻译。AC-SET-003-01/02 full。 |
| `PRD-SET-005` | 快捷键·关于·版本 | `implemented` | 帮助、聚焦、发送/换行、Esc 中止和版本失败重试可用。AC-SET-005-01/02 full。 |
| `PRD-SET-004` | 数据目录·备份·恢复 | `implemented` | 可从 UI 创建/导入/下载备份；真实进程重启恢复、回滚和迁移已验证。AC-SET-004-01/02 full。 |
| `PRD-SET-006` | 能力管理（MCP/CLI/Skills/目录） | `implemented` | 数据与能力入口可达；能力清单空/加载/失败/403/重试不沿用旧数据。AC-SET-006-01/02 full。 |
| `PRD-SYS-001` | 本地单用户与鉴权边界 | `implemented` | 本地访问与拒绝外部 Host/Origin 已验证；AC-SYS-001-01/02 full。 |
| `PRD-SYS-002` | 权限 fail-closed | `implemented` | 空/错误/403 时清除旧策略并禁用编辑；权限拒绝流程已验证。AC-SYS-002-01/02 full。 |
| `PRD-SYS-004` | 数据备份·迁移·回滚 | `implemented` | 同候选进程重启后核对 SQLite/工作区内容，验证回滚及导入新数据目录。AC-SYS-004-01/02 full。 |
| `PRD-SYS-003` | 健康检查与运行时状态 | `implemented` | 健康、运行时与日志的加载/空/失败/403/重试有实际 UI 状态。AC-SYS-003-01/02 full。 |
| `PRD-SYS-005` | 日志与审计 | `implemented` | 审计分页和持久事件可回读；空/加载/失败/403 清旧并可重试。AC-SYS-005-01/02 full。 |
| `PRD-SYS-006` | 安装·升级·便携包 | `implemented` | 已验证真实校验包下载与平台说明；仅 Windows 原生安装/升级/回退未在该候选上实机闭环，AC-SYS-006-01 partial、AC-SYS-006-02 full。 |

**未实现项（unimplemented）**：无。仍为 partial 的功能不得视为 AC 全覆盖。

> 说明：`implemented` 表示功能路径已交付；AC 覆盖另按独立同候选证据统计。当前为 23/24 AC full，唯一 partial 为 Windows 原生生命周期验收 `AC-SYS-006-01`。详见测试计划与验收索引。

## 7. 依赖、风险与待确认

- 依赖：`SET`、`SYS` 的能力必须与现有 FE/COMP/契约一致；冲突时以本 spec 的产品行为为准，并开变更包修正。
- 风险：旧 `docs/tasks/frontend.md` 与后端能力面不一致；本 spec 不把“后端有接口”当“前端可用”。
- 待确认：剩余异常态、全域本地化覆盖及非本机平台安装错误恢复的验收范围。
- 证据：测试计划 [`../../test/P8-SET/test-plan.md`](../../test/P8-SET/test-plan.md)；未执行项一律 `missing`。


## 8. 2026-12-04 acceptance evidence

- The repository acceptance index [`../../test/ten-domain-acceptance.md`](../../test/ten-domain-acceptance.md) is the source of record for evidence paths and cross-platform qualifications. Reproduce browser suites with `node frontend/e2e/five/build.mjs <out>/build` followed by `node frontend/e2e/five/isolated.mjs <out>/build/build.json <out>/browser 43010 p8,p8-entry,p8-boundaries,p8-ops,p8-about,p8-backup-input`.
- On exact P8 candidate `cd23708`, Chrome standard P8 passed 24/24; supplemental entry, fail-closed, operations, about, and backup-input suites also passed. The same-candidate native restart/restore, rollback, migration, and packaged artifact evidence raises the qualification matrix to **23/24 full, 1 partial**. The only partial is `AC-SYS-006-01`, awaiting same-candidate Windows native install/upgrade/rollback. The 2026-12-04 final source `1a8c67c` is a descendant; subsequent changes in that source line do not alter P8 product behavior.
- The Linux Node 22.23.5 run for `SystemConsole.integration.test.tsx` passed 10/10, including the backup and portable-package download feedback assertions.
- Frontend formal coverage at source `a45b590`: unit 240/240, 4112/4322 lines (95.14%); integration 123/123, 4113/4322 lines (95.16%). `npm run typecheck` passes at that source.
