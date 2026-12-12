# 司墨产品 Backlog（未实现 PRD）

状态：**active（backlog，不代表完成）** — 本文件只登记当前 `unimplemented` 的产品功能点与推进顺序，不创建变更包、不写代码、不改变任何 PRD 的实现状态。
> 关联：[`TREE.md`](TREE.md) · [`TRACEABILITY.md`](TRACEABILITY.md) · [`SPEC-GAP.md`](SPEC-GAP.md) · [`ID-SPEC.md`](ID-SPEC.md)。
> 当前统计：P1–P10 产品规格登记 **0 个 `unimplemented` PRD**；历史 13 项快照保留在 §3，不作为当前待办。

## 1. 当前未实现清单

2026-12-12，10个一级功能分类下的73个功能点均有可运行实现，本表无待实现功能点。完整分类与正式入口见[功能树](TREE.md#3-l2--l3-功能点)。同版验收、环境见证和历史问题按[正式产品源码登记](../../specs/test/ten-domain-acceptance.md#qualification-20261212)追踪。

| 当前 unimplemented PRD | 数量 |
|---|---:|
| 无 | 0 |

## 2. 口径

- **纳入条件**：仅登记产品 spec 中当前状态为 `unimplemented` 的 PRD；`partial` 不列入 backlog。
- **完成定义**：以产品 spec 的状态为准；状态变化后同步 TREE、TRACEABILITY、SPEC-GAP 与本表，并保留可定位的测试证据。
- **历史记录**：§3 的 13 项清单及建议分批反映 2026-11-20 的规划快照，不代表当前状态或排期。

## 3. 历史快照与口径（2026-11-20）

- **纳入条件**：产品 spec 中 `实现状态：unimplemented` 的 PRD；有设计/契约但没有可用实现和完整验收的，也按 `unimplemented` 处理。
- **优先级**：沿用产品 spec 的 P0/P1/P2；P0 表示应先补产品与开发 spec，不代表已经排期或本轮实现。
- **完成定义**：六类产物齐备（产品 spec、前端/后端开发 spec、组件 spec 如适用、任务卡、测试 spec）+ 当前 build 执行证据 + 独立验收；仅“文档写好”不算完成。
- **本轮边界（2026-11-20）**：只做文档收口；不创建 `specs/changes/`、不改代码、不改 8787、不改 data。表中“是否本轮实现”全部为**否**。
- **与 kernel 的边界**：P5–P9 的 change 包与 `docs/testing/BACKEND-EVIDENCE-20261120.md` 由 kernel 负责；本文件不与其写作用域冲突，也不预填其 evidence。

### 历史未实现清单（13 项，编号沿用原表）

> P2 任务与执行已于 2026-11-27 复核：`PRD-TASK-003`、`PRD-TASK-005` 已实现，`PRD-TASK-004` 转 `partial`（C3/C4 对话分级证据缺失），三条移出本清单。

| # | PRD | 能力 | 当前状态 | 缺口 | 优先级 | 依赖 | 建议下一步 | 是否本轮实现 |
|---:|---|---|---|---|---|---|---|---|
| 4 | [`PRD-WORK-005`](../../specs/product/P3-WORK/spec.md#prd-work-005) | 自定义视图 13 类块 | `unimplemented` | 只有视图 Schema/渲染契约，无前端页面、无测试 | P1 | [视图契约](../m24-view-contract.md)、工作台/右栏 | 先做 13 块视图 schema→前端只读渲染 MVP，补组件与 AC，再开 change 包 | 否 |
| 5 | [`PRD-MEM-006`](../../specs/product/P5-MEM/spec.md#prd-mem-006) | 记忆迁移与索引 | `unimplemented` | 迁移/索引只有契约；无迁移回滚与兼容性测试 | P2 | [记忆契约](../m21-memory-contract.md)、数据库迁移 | 先做迁移 dry-run/回滚/索引兼容设计，补数据迁移测试，再开 change 包 | 否 |
| 6 | [`PRD-TEAM-004`](../../specs/product/P6-TEAM/spec.md#prd-team-004) | 团队只读投影与对话创建 | `unimplemented` | 只读投影/通过对话创建仍为设计；无验收 | P1 | [`TEAM`](../team-contract.md)、权限 | 先定只读投影字段与对话创建入口/权限，补 TEAM 开发 spec，再开 change 包 | 否 |
| 7 | [`PRD-TEAM-006`](../../specs/product/P6-TEAM/spec.md#prd-team-006) | 子代理并行与团队任务板 | `unimplemented` | 子代理并行/任务板未实现；只有流程文档与契约 | P2 | [任务契约](../m10-contract.md) / [`TEAM`](../team-contract.md) | 先定并行调度与任务板数据源，补任务与团队契约，再开 change 包 | 否 |
| 8 | [`PRD-SCHED-005`](../../specs/product/P7-SCHED/spec.md#prd-sched-005) | 失败·重试·通知 | `unimplemented` | 失败重试/通知未实现；无产品规则 | P2 | [调度契约](../m13-contract.md)、通知投递 | 先定失败分类/重试退避/通知渠道，补调度契约，再开 change 包 | 否 |
| 9 | [`PRD-SET-003`](../../specs/product/P8-SET/spec.md#prd-set-003) | 外观·主题·语言 | `unimplemented` | 只有浅色暖纸基线；无主题/语言设置 | P2 | [`DESIGN`](../../DESIGN.md)、设置壳层 | 先出主题/语言 token 与切换设计，评估与 `DESIGN.md` 基线关系，再开 change 包 | 否 |
| 10 | [`PRD-SET-005`](../../specs/product/P8-SET/spec.md#prd-set-005) | 快捷键·关于·版本 | `unimplemented` | 无快捷键帮助/关于页 | P2 | 应用壳层、build-id/版本来源 | 先定快捷键表、关于页与版本展示来源，补前端任务卡，再开 change 包 | 否 |
| 11 | [`PRD-SET-006`](../../specs/product/P8-SET/spec.md#prd-set-006) | 能力管理（MCP/CLI/Skills/目录） | `unimplemented` | 只有 P2 backlog；无实现、无测试 | P2 | [工具契约](../m9-contract.md)、[`capability-catalog`](capability-catalog.md) | 先定能力目录/权限/安装卸载边界，补工具契约，再开 change 包 | 否 |
| 12 | [`PRD-TOOL-003`](../../specs/product/P9-TOOL/spec.md#prd-tool-003) | Skills 发现与加载 | `unimplemented` | 后端无 skills 代码/测试；产品 spec 原 partial 为文档不一致，按 backend 口径降级 | P1 | [运行时契约](../m20-contract.md)、工具运行时 | 先补 Skills 发现/加载/权限与失败路径的后端实现和测试，再开 change 包 | 否 |
| 13 | [`PRD-TOOL-004`](../../specs/product/P9-TOOL/spec.md#prd-tool-004) | MCP 接入 | `unimplemented` | 未实现；无协议/安全验收 | P2 | MCP 传输、鉴权、审计、沙盒 | 先定 MCP 传输/鉴权/超时/审计与安全验收，再开 change 包 | 否 |
| 14 | [`PRD-TOOL-007`](../../specs/product/P9-TOOL/spec.md#prd-tool-007) | 能力目录 L0–L3 | `unimplemented` | 只有 capability-catalog 草案；无实现、无测试 | P2 | [`capability-catalog`](capability-catalog.md)、P9 工具面 | 先把目录草案收敛为 L0–L3 可执行模型与入口，再开 change 包 | 否 |
| 15 | [`PRD-METRIC-006`](../../specs/product/P10-METRIC/spec.md#prd-metric-006) | 导出·对比·告警 | `unimplemented` | 未实现；无导出/告警测试 | P2 | [`metrics-dashboard`](metrics-dashboard.md)、指标 API/遥测 | 先定导出格式、对比口径、告警阈值与权限，补指标契约，再开 change 包 | 否 |
| 16 | [`PRD-CONV-011`](../../specs/product/P1-CONV/spec.md#prd-conv-011) | 会话负责人根据进展自动创建或复用子会话跟进 | `unimplemented` | 待验证事项判断、复用/新建和多级归属；主会话可为空根 | 待定 | [TASK-004](../../specs/product/P2-TASK/spec.md#prd-task-004)、[TASK-005](../../specs/product/P2-TASK/spec.md#prd-task-005) | 按 [CHG-CONV-009](../../specs/changes/CHG-CONV-009/proposal.md) 实现并执行 [TC-P1-CONV-063 至 068](../../specs/test/P1-CONV/test-plan.md#followup-conv-011) | 否 |

### 历史建议分批

### 第 1 批：P2 收尾（补对话分级证据与预算接线）

1. `PRD-TASK-004` 复杂度分级与确认门禁（补 C3/C4 经 `/api/chat` 的对话分级断言与 C4 集成测试）
2. `PRD-TASK-006` 取消·重试·预算与恢复（接通 `/api/tasks/{id}/runtime` 的真实预算）

理由：两者是 P2 仅剩的 partial 项；先补证据与预算接线，再决定是否开 P2 变更包把覆盖轴升级。

### 第 2 批：P1（有契约、缺产品闭环）

1. `PRD-WORK-005` 自定义视图 13 类块
2. `PRD-TEAM-004` 团队只读投影与对话创建

理由：已有团队契约，缺前端入口、权限与验收；可先做只读/只展示 MVP，再做写路径。

### 第 3 批：P2（按依赖解锁）

`PRD-MEM-006`、`PRD-TEAM-006`、`PRD-SCHED-005`、`PRD-SET-003/005/006`、`PRD-TOOL-004/007`、`PRD-METRIC-006`。

理由：多为跨域能力或设置/目录类，需先有稳定契约、权限模型或通知/遥测基础；不建议与 P0 并行抢同一运行时。

### 未实现项的完成门槛

每个 PRD 从 backlog 移出前必须满足：

1. `specs/product/<域>/spec.md` 的 PRD 场景/行为/AC/状态已更新，且不再是 `unimplemented`。
2. 有对应 change 包（proposal/spec/design/frontend/backend/tasks/test-plan/evidence；不涉及侧写 `N/A + 理由`）。
3. 有独立测试用例与当前 build 的执行证据；未跑不得写“通过”。
4. 有独立验收记录；实现者不得自签。
5. `TREE.md`、`TRACEABILITY.md`、`SPEC-GAP.md` 与本文件同步更新；本文件只保留仍未完成项，完成项移入历史/归档。

### 与 kernel / evidence 的衔接（历史说明）

- P5–P9 的 change 包与 `docs/testing/BACKEND-EVIDENCE-20261120.md` 由 kernel 负责；本文件**不**创建或修改 `specs/changes/`，也不预填其证据。
- kernel 完成 evidence 后，再由对应 owner 把证据映射到 `specs/test/<域>/test-plan.md` 与 `TRACEABILITY.md`；映射时必须区分“部分用例执行”和“PRD 覆盖”，不得因为 backlog 项有局部证据就升级。
- 本文件是规划清单，不是排期承诺；优先级变化必须回写产品 spec 与 TREE，而不是只改本表。

### 维护规则

- 新增 `unimplemented` PRD：同步加入本表、TREE 状态列与 SPEC-GAP，缺一不可。
- 完成/降级：必须附 change 包、测试证据与独立验收；只删本表行不算完成。
- 本轮（2026-11-20）只建本文件与 TREE backlog 链接；不改任何代码、测试、运行实例或 `specs/changes/`。
