# 司墨产品功能树（TREE）

> 状态：**active**（2026-12-12，第二阶段正式产品源码）
> 司墨产品按一级功能分类、二级功能分类组织，可按需递归细分。分类下列可验收的功能点，每个功能点保留稳定 PRD 编号。
> ID 规则见 [`ID-SPEC.md`](ID-SPEC.md)；三列追溯见 [`TRACEABILITY.md`](TRACEABILITY.md)；缺口见 [`SPEC-GAP.md`](SPEC-GAP.md)。
> 实现状态记录可由用户正式进入、在源码定位并有实际运行记录的功能；部分实现和设计项分别登记。正式验收另核指定源码、平台、编号标准及适用的补充条件。
> **Backlog**：`unimplemented` 状态列已链接 [`BACKLOG.md`](BACKLOG.md)；backlog 是待办清单，不代表排期、实现或验收。

## 1. 功能分类与功能点

```mermaid
mindmap
  root((司墨产品能力树))
    P1 会话与消息
      会话管理
      消息与渲染
      输入与发送
      多标签与同步
      右栏会话投影
      会话内任务与编排
        会话负责人根据进展自动创建或复用子会话跟进
    P2 任务与执行
      任务生命周期
      长任务与异步
      复杂度与归属
    P3 工作台与视图
      入口与导航
      统计与趋势
      交付物入口
      自定义视图
    P4 文件与交付物
      文件聚合
      上传与附件
      交付物
      预览与下载
      文件生成
    P5 记忆
      条目与作用域
      实体与冲突
      召回
    P6 团队与智能体
      智能体 roster
      成员与隔离
      模板与触发器
      投影与任务板
    P7 调度
      任务与列表
      执行与幂等
      规则与时区
      失败与通知
    P8 设置与系统
      模型与权限
      外观与快捷键
      数据与能力
      安全与备份
      运维与安装
    P9 工具与能力
      工具运行时
      Skills 与 CLI
      外部能力
      能力目录
    P10 指标
      性能与质量
      延迟与窗口
      明细与导出
```

## 2. 一级功能分类总览
<a id="2-域总览"></a>

本产品有 **10 个一级功能分类、41 个二级功能分类、73 个功能点**。本次逐点对照正式入口、源码和过往实际运行，73个功能点均有用户可达的实现路径。每个功能点的实际入口和源码列在第3节。

本表锚定的实现依据来自产品源码 `19949bd07fb52b5f089bb0643553885c12f90fc1`。213条编号验收标准、124项分类与环境补充条件及已知问题分别核证。此版的双平台网页检查及 Windows 外接工作区回退出现失败。后继版本等待独立复验。12月4日的实现快照保留在[历史登记](#tree-snapshot-20261204)。[各版验收依据](../../specs/test/ten-domain-acceptance.md#qualification-20261212) · [本表核对的产品源码](https://github.com/YJM1024/simo/tree/19949bd07fb52b5f089bb0643553885c12f90fc1) · [同版检查](https://github.com/YJM1024/simo/commit/19949bd07fb52b5f089bb0643553885c12f90fc1/checks)

| 一级功能分类 | 二级功能分类数 | 已有实现路径／功能点 | 同版正式验收 |
|---|---:|---:|---|
| [P1 会话与消息](#p1) | 6 | 14／14 | [待后继验收](../../specs/test/ten-domain-acceptance.md#qualification-20261212) |
| [P2 任务与执行](#p2) | 3 | 6／6 | [待后继验收](../../specs/test/ten-domain-acceptance.md#qualification-20261212) |
| [P3 工作台与视图](#p3) | 4 | 5／5 | [待后继验收](../../specs/test/ten-domain-acceptance.md#qualification-20261212) |
| [P4 文件与交付物](#p4) | 5 | 6／6 | [待后继验收](../../specs/test/ten-domain-acceptance.md#qualification-20261212) |
| [P5 记忆](#p5) | 3 | 6／6 | [待后继验收](../../specs/test/ten-domain-acceptance.md#qualification-20261212) |
| [P6 团队与智能体](#p6) | 4 | 6／6 | [待后继验收](../../specs/test/ten-domain-acceptance.md#qualification-20261212) |
| [P7 调度](#p7) | 4 | 5／5 | [待后继验收](../../specs/test/ten-domain-acceptance.md#qualification-20261212) |
| [P8 设置与系统](#p8) | 5 | 12／12 | [待后继验收](../../specs/test/ten-domain-acceptance.md#qualification-20261212) |
| [P9 工具与能力](#p9) | 4 | 7／7 | [待后继验收](../../specs/test/ten-domain-acceptance.md#qualification-20261212) |
| [P10 指标](#p10) | 3 | 6／6 | [待后继验收](../../specs/test/ten-domain-acceptance.md#qualification-20261212) |

## 3. 各级功能分类与功能点
<a id="3-l2--l3-功能点"></a>

### P1 · 会话与消息
<a id="p1"></a>

范围：会话树、消息流、发送/流式、输入、时间轴、未读；并含 `SYNC` 的跨域边界。

历史快照（2026-11-22 收口，2026-11-26 补 `CONV-009`；不含后续新增的 `CONV-011`）：33 条 AC = **33 通过 / 0 部分**（`AC-CONV-006-02` 由 CDP 合成组合态证据转 pass，物理输入法只作环境限制）。P1 覆盖 **13 covered / 0 conditional / 0 not covered / 0 gap**（验收面 13 = `CONV-001..009` + `SYNC-001..004`：`CONV-006` 已闭环（`IME-EVIDENCE-20261122.md`）；`CONV-005` 已闭环，停止按消息定向、双流只停目标（`stop_interrupt_test.go:402`），停止机制由 `stop_upstream_test.go` 按假上游证明（`STOP-UPSTREAM-EVIDENCE-20261122.md`）；`CONV-008` 已闭环，真机 304 已补；`CONV-009` 见下条）。逐项见 [STOP-UPSTREAM-EVIDENCE](../testing/STOP-UPSTREAM-EVIDENCE-20261122.md)、[IME 证据](../testing/IME-EVIDENCE-20261122.md)、[第八轮验收](../testing/ACCEPT-CONV-8-20261122.md)、[test-plan](../../specs/test/P1-CONV/test-plan.md) 与 [CONV-CLOSURE](CONV-CLOSURE.md)。

2026-11-26 完成 `PRD-CONV-009`（会话内任务与编排，新增 L2）：实现状态 `implemented`、覆盖 `covered`，26 条 AC 全部 pass（560 条断言），变更包 `CHG-CONV-007` 已签发，验收报告 [`ACCEPT-CONV-007-R5`](../testing/ACCEPT-CONV-007-R5-20261126.md)、复盘 [`RETRO-CHG-CHG-CONV-007`](../plan/RETRO-CHG-CHG-CONV-007.md)。形态以原型 `docs/design/task-prototype-v3-20261123.html` 九屏为准。该功能组只承担会话内任务的呈现、编排与归属，任务执行器与生命周期仍归 P2-TASK。

#### 二级功能分类 · 会话管理
<a id="l2--会话管理"></a>

场景 A / B：会话导航与生命周期（树加载、选中/新建、重命名、归档/恢复、归档只读）；搜索与未读。

| PRD | 功能点 | P | 实现状态 | 覆盖 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|---|
| `PRD-CONV-001` | 会话树与主会话 | P0 | `implemented` | `covered` | [spec](../../specs/product/P1-CONV/spec.md#prd-conv-001) | [CHG-CONV-001](../../specs/changes/CHG-CONV-001/spec.md) | [FE-001](../../specs/FE-001-frontend-rebuild/spec.md) / [FE-003](../../specs/FE-003-chat-capabilities/spec.md) / [M1](../m1-contract.md) | — | [TC-P1-001](../../specs/test/P1-CONV/test-plan.md#tc-p1-001) | 对话左侧会话树，选中、置顶并查看主会话。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |
| `PRD-CONV-002` | 会话生命周期 | P0 | `implemented` | `covered` | [spec](../../specs/product/P1-CONV/spec.md#prd-conv-002) | [CHG-CONV-001](../../specs/changes/CHG-CONV-001/spec.md) | [FE-001](../../specs/FE-001-frontend-rebuild/spec.md) / [FE-003](../../specs/FE-003-chat-capabilities/spec.md) / [FE-004](../../specs/FE-004-first-run-empty/spec.md) / [M1](../m1-contract.md) | — | [TC-P1-002](../../specs/test/P1-CONV/test-plan.md#tc-p1-002) | 左栏新建、会话菜单的重命名、归档和恢复。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |
| `PRD-CONV-003` | 会话搜索与未读 | P1 | `implemented` | `covered` | [spec](../../specs/product/P1-CONV/spec.md#prd-conv-003) | [CHG-CONV-001](../../specs/changes/CHG-CONV-001/spec.md) | [FE-003](../../specs/FE-003-chat-capabilities/spec.md) / [M1](../m1-contract.md) | — | [TC-P1-003](../../specs/test/P1-CONV/test-plan.md#tc-p1-003) | 左栏搜索框及会话未读点。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |

#### 二级功能分类 · 消息与渲染
<a id="l2--消息与渲染"></a>

场景 C：消息渲染与祖先（角色/分类/Markdown/复制/流式/失败/卡片只读/祖先逐级/时间轴）。

| PRD | 功能点 | P | 实现状态 | 覆盖 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|---|
| `PRD-CONV-004` | 消息流与渲染 | P0 | `implemented` | `covered` | [spec](../../specs/product/P1-CONV/spec.md#prd-conv-004) | [CHG-CONV-002](../../specs/changes/CHG-CONV-002/spec.md) | [FE-001](../../specs/FE-001-frontend-rebuild/spec.md) / [FE-003](../../specs/FE-003-chat-capabilities/spec.md) / [M1](../m1-contract.md) / [M14](../m14-contract.md) | [COMP-message-colors](../../specs/COMP-message-colors/spec.md) | [TC-P1-004](../../specs/test/P1-CONV/test-plan.md#tc-p1-004) | 消息流内的文本、复制按钮和交互卡。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |
| `PRD-CONV-007` | 祖先消息整级加载 | P1 | `implemented` | `covered` | [spec](../../specs/product/P1-CONV/spec.md#prd-conv-007) | [CHG-CONV-002](../../specs/changes/CHG-CONV-002/spec.md) | [FE-007](../../specs/FE-007-ancestor-messages/spec.md) / [M1](../m1-contract.md) / [M14](../m14-contract.md) | [COMP-timeline-groups](../../specs/COMP-timeline-groups/spec.md) / [COMP-timeline-tip](../../specs/COMP-timeline-tip/spec.md) | [TC-P1-005](../../specs/test/P1-CONV/test-plan.md#tc-p1-005) | 对话内的上级历史和分组时间轴。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |

#### 二级功能分类 · 输入与发送
<a id="l2--输入与发送"></a>

场景 D：输入与发送（快捷键/IME/失败重试/防重复/停止/归档禁用）。

| PRD | 功能点 | P | 实现状态 | 覆盖 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|---|
| `PRD-CONV-005` | 发送·流式·断线重连 | P0 | `implemented` | `covered`（停止按 `messageId` 定向，`stop_upstream_test.go` 证明停止后上游 context 10ms 取消、delta 0、idle 在 retracted 之后） | [spec](../../specs/product/P1-CONV/spec.md#prd-conv-005) | [CHG-CONV-003](../../specs/changes/CHG-CONV-003/spec.md) | [FE-002](../../specs/FE-002-chat-robustness/spec.md) / [M1](../m1-contract.md) | — | [TC-P1-006](../../specs/test/P1-CONV/test-plan.md#tc-p1-006) | 输入框发送、生成期间停止、恢复连接。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |
| `PRD-CONV-006` | Composer 输入与快捷键 | P0 | `implemented` | `covered`（IME 由 CDP 合成组合态五点验证；物理输入法未覆盖只作环境限制） | [spec](../../specs/product/P1-CONV/spec.md#prd-conv-006) | [CHG-CONV-003](../../specs/changes/CHG-CONV-003/spec.md) | [FE-006](../../specs/FE-006-chat-experience/spec.md) / [M1](../m1-contract.md) | [COMP-composer-send-mode](../../specs/COMP-composer-send-mode/spec.md) | [TC-P1-007](../../specs/test/P1-CONV/test-plan.md#tc-p1-007) | 对话底部输入框及发送模式。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |

#### 二级功能分类 · 多标签与同步
<a id="l2--多标签与同步"></a>

场景 E：实时同步与多标签（WS 三态、`since` 回放、active/ancestor/read 广播、设置同步）。

| PRD | 功能点 | P | 实现状态 | 覆盖 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|---|
| `PRD-SYNC-001` | WS 连接与重连 | P0 | `implemented` | `covered` | [spec](../../specs/product/P1-CONV/spec.md#prd-sync-001) | [CHG-CONV-004](../../specs/changes/CHG-CONV-004/spec.md) | [FE-002](../../specs/FE-002-chat-robustness/spec.md) / [M1](../m1-contract.md) | — | [TC-P1-008](../../specs/test/P1-CONV/test-plan.md#tc-p1-008) | 对话页连接状态、断网后重新进入。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/app.tsx) |
| `PRD-SYNC-002` | 多标签 active/ancestor/read cursor | P0 | `implemented` | `covered` | [spec](../../specs/product/P1-CONV/spec.md#prd-sync-002) | [CHG-CONV-004](../../specs/changes/CHG-CONV-004/spec.md) | [FE-009](../../specs/FE-009-web-multitab/spec.md) / [M1](../m1-contract.md) | — | [TC-P1-009](../../specs/test/P1-CONV/test-plan.md#tc-p1-009) | 同源两个真实标签的会话选择与祖先/阅读状态。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/tabsync.ts) |
| `PRD-SYNC-003` | 发送模式/设置跨标签同步 | P1 | `implemented` | `covered` | [spec](../../specs/product/P1-CONV/spec.md#prd-sync-003) | [CHG-CONV-004](../../specs/changes/CHG-CONV-004/spec.md) | [FE-006](../../specs/FE-006-chat-experience/spec.md) / [M1](../m1-contract.md) | [COMP-composer-send-mode](../../specs/COMP-composer-send-mode/spec.md) | [TC-P1-010](../../specs/test/P1-CONV/test-plan.md#tc-p1-010) | 输入框发送快捷键设置，在另一标签读取。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |
| `PRD-SYNC-004` | 未读与已读游标 | P1 | `implemented` | `covered` | [spec](../../specs/product/P1-CONV/spec.md#prd-sync-004) | [CHG-CONV-005](../../specs/changes/CHG-CONV-005/spec.md) | [FE-003](../../specs/FE-003-chat-capabilities/spec.md) / [M1](../m1-contract.md) | — | [TC-P1-011](../../specs/test/P1-CONV/test-plan.md#tc-p1-011) | 后台会话未读点，进入会话自动标为已读。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/app.tsx) |

#### 二级功能分类 · 右栏会话投影
<a id="l2--右栏会话投影"></a>

场景 F：右栏会话投影（目标/输入/状态、任务组、交付物只读、加载/错误/重试/空态、展开折叠、`messageId` 定位）。

| PRD | 功能点 | P | 实现状态 | 覆盖 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|---|
| `PRD-CONV-008` | 右栏会话投影（新增） | P1 | `implemented` | `covered`（375 四态截图与真机 304 已补，见 [ACCEPT-CONV-8](../testing/ACCEPT-CONV-8-20261122.md)） | [spec](../../specs/product/P1-CONV/spec.md#prd-conv-008) | [CHG-CONV-006](../../specs/changes/CHG-CONV-006/proposal.md) | [FE-001](../../specs/FE-001-frontend-rebuild/spec.md) / [M1](../m1-contract.md) | — | [TC-P1-CONV-008](../../specs/test/P1-CONV/test-plan.md#tc-p1-conv-008) | 右栏概览、任务分组、交付物及收起入口。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |

#### 二级功能分类 · 会话内任务与编排
<a id="l2--会话内任务与编排"></a>

场景 I：会话内任务与编排（单个/批量创建、任务卡片与汇总卡、右栏三标签与 40px 竖条、概览四节折叠与定位、任务标签厚卡与四态筛选、计划与边做边想只读详情、任务图弹窗、等待语义、失败与取消、交付物下载、归属与无系统超时）。

新增场景中，当前会话负责人根据用户输入或任务进展跟进独立事项，必要时创建或复用直接子会话。输入、执行、进度与结果都可以留在子会话，子会话负责人也可继续分支。`main` 可正常承接业务，也可只保留树根，保持 **0 条自有消息（含进度和摘要）、0 个任务**。根为空时，由当前业务会话处理判断、审批和调度，保留本地结果，无须向根汇报。祖先视图可按需只读聚合。分级确认与任务归属分别沿用 [TASK-004](../../specs/product/P2-TASK/spec.md#prd-task-004)、[TASK-005](../../specs/product/P2-TASK/spec.md#prd-task-005)。

| PRD | 功能点 | P | 实现状态 | 覆盖 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|---|
| `PRD-CONV-009` | 会话内任务与编排（新增） | P1 | `implemented` | `covered`（26 条 AC pass、560 条断言；见 [ACCEPT-CONV-007-R5](../testing/ACCEPT-CONV-007-R5-20261126.md)） | [spec](../../specs/product/P1-CONV/spec.md#prd-conv-009) | [CHG-CONV-007](../../specs/changes/CHG-CONV-007/proposal.md) | — | — | [TC-P1-CONV-009](../../specs/test/P1-CONV/test-plan.md#tc-p1-conv-009) | 消息方案卡、任务右栏、详情、依赖关系和交付物。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/tasks.tsx) |
| `PRD-CONV-011` | 会话负责人根据进展自动创建或复用子会话跟进 | 待定 | `implemented` | `partial` | [P1 产品规格](../../specs/product/P1-CONV/spec.md#prd-conv-011) | [CHG-CONV-009](../../specs/changes/CHG-CONV-009/proposal.md) | — | — | [TC-P1-CONV-063 至 068](../../specs/test/P1-CONV/test-plan.md#followup-conv-011) | 实际会话消息/后台进展、跟进面板与来源链接。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SessionFollowups.tsx) |

### P2 · 任务与执行
<a id="p2"></a>

范围：任务生命周期、执行组、复杂度/确认、子会话、取消/重试、预算

#### 二级功能分类 · 任务生命周期
<a id="l2--任务生命周期"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-TASK-001` | 任务生命周期与执行组 | P0 | `implemented` | [spec](../../specs/product/P2-TASK/spec.md#prd-task-001) | [CHG-B1-001](../../specs/changes/CHG-B1-001/spec.md)（AC 已改写为可判定） | [M1](../m1-contract.md) / [M10](../m10-contract.md) | — | [TC-P2-001](../../specs/test/P2-TASK/test-plan.md#tc-p2-001) | 右栏任务列表、任务详情和执行步骤。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/tasks.tsx) |
| `PRD-TASK-002` | 任务概览与进度 | P0 | `implemented` | [spec](../../specs/product/P2-TASK/spec.md#prd-task-002) | [CHG-B1-001](../../specs/changes/CHG-B1-001/spec.md)（AC 已改写为可判定） | [M14](../m14-contract.md) / [M18](../m18-contract.md) | — | [TC-P2-002](../../specs/test/P2-TASK/test-plan.md#tc-p2-002) | 右栏概览、状态筛选和任务详情。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/tasks.tsx) |

#### 二级功能分类 · 长任务与异步
<a id="l2--长任务与异步"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-TASK-003` | 长任务异步与开始/结束消息 | P0 | `implemented` | [spec](../../specs/product/P2-TASK/spec.md#prd-task-003) | [CHG-B1-001](../../specs/changes/CHG-B1-001/spec.md)（AC 已改写为可判定） | [M19](../m19-contract.md) | — | [TC-P2-003](../../specs/test/P2-TASK/test-plan.md#tc-p2-003) | 聊天中的任务开始、执行步骤和结束回执。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/tasks.tsx) |
| `PRD-TASK-006` | 取消·重试·预算·恢复 | P1 | `implemented` | [spec](../../specs/product/P2-TASK/spec.md#prd-task-006) | [CHG-B1-001](../../specs/changes/CHG-B1-001/spec.md)（AC 已改写为可判定） | [M19](../m19-contract.md) | — | [TC-P2-004](../../specs/test/P2-TASK/test-plan.md#tc-p2-004) | 运行中任务详情的预算、取消、重试与恢复。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/tasks.tsx) |

#### 二级功能分类 · 复杂度与归属
<a id="l2--复杂度与归属"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-TASK-004` | 复杂度分级与确认门禁 | P0 | `implemented` | [spec](../../specs/product/P2-TASK/spec.md#prd-task-004) | —（AC 已改写为可判定，CHG-B1-001） | [M10](../m10-contract.md) | — | [TC-P2-005](../../specs/test/P2-TASK/test-plan.md#tc-p2-005) | 自然语言发送工作请求、方案卡确认或拒绝。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |
| `PRD-TASK-005` | 子会话与任务归属 | P0 | `implemented` | [spec](../../specs/product/P2-TASK/spec.md#prd-task-005) | —（AC 已改写为可判定，CHG-B1-001） | [M1](../m1-contract.md) / [M10](../m10-contract.md) | — | [TC-P2-006](../../specs/test/P2-TASK/test-plan.md#tc-p2-006) | C3/C4 方案确认后点入下一级会话查看其任务。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |

### P3 · 工作台与视图
<a id="p3"></a>

范围：工作台、统计卡、趋势、交付物入口、自定义视图

#### 二级功能分类 · 入口与导航
<a id="l2--入口与导航"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-WORK-001` | 双页导航与工作台入口 | P0 | `implemented` | [spec](../../specs/product/P3-WORK/spec.md#prd-work-001) | [FE-001](../../specs/FE-001-frontend-rebuild/spec.md) / [FE-005](../../specs/FE-005-workbench/spec.md) | [FE-001](../../specs/FE-001-frontend-rebuild/spec.md) / [FE-005](../../specs/FE-005-workbench/spec.md) / [M1](../m1-contract.md) | — | [TC-P3-001](../../specs/test/P3-WORK/test-plan.md#tc-p3-001) | 导航栏“对话”和“工作台”。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/app.tsx) |

#### 二级功能分类 · 统计与趋势
<a id="l2--统计与趋势"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-WORK-002` | 用量与统计卡 | P0 | `implemented` | [spec](../../specs/product/P3-WORK/spec.md#prd-work-002) | [FE-005](../../specs/FE-005-workbench/spec.md) | [FE-005](../../specs/FE-005-workbench/spec.md) / [M1](../m1-contract.md) | — | [TC-P3-002](../../specs/test/P3-WORK/test-plan.md#tc-p3-002) | 工作台统计卡。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/workbench/WorkbenchSummary.tsx) |
| `PRD-WORK-003` | 每日趋势与最近活动 | P1 | `implemented` | [spec](../../specs/product/P3-WORK/spec.md#prd-work-003) | [FE-005](../../specs/FE-005-workbench/spec.md) | [FE-005](../../specs/FE-005-workbench/spec.md) / [M1](../m1-contract.md) | — | [TC-P3-003](../../specs/test/P3-WORK/test-plan.md#tc-p3-003) | 工作台每日趋势、最近活动和进入会话按钮。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/workbench/WorkbenchSummary.tsx) |

#### 二级功能分类 · 交付物入口
<a id="l2--交付物入口"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-WORK-004` | 工作台交付物与三态 | P0 | `implemented` | [spec](../../specs/product/P3-WORK/spec.md#prd-work-004) | [FE-004](../../specs/FE-004-first-run-empty/spec.md) / [FE-005](../../specs/FE-005-workbench/spec.md) | [FE-004](../../specs/FE-004-first-run-empty/spec.md) / [FE-005](../../specs/FE-005-workbench/spec.md) / [M11](../m11-contract.md) | — | [TC-P3-004](../../specs/test/P3-WORK/test-plan.md#tc-p3-004) | 工作台交付物卡的预览、下载与返回对话。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/WorkbenchDeliverables.tsx) |

#### 二级功能分类 · 自定义视图
<a id="l2--自定义视图"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-WORK-005` | 自定义视图 13 类块 | P1 | `implemented` | [spec](../../specs/product/P3-WORK/spec.md#prd-work-005) | — | [M24](../m24-view-contract.md) | — | [TC-P3-005](../../specs/test/P3-WORK/test-plan.md#tc-p3-005) | 工作台自定义视图的编辑、预览与块操作。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/workbench/CustomViews.tsx) |

### P4 · 文件与交付物
<a id="p4"></a>

范围：会话文件、上传/附件、交付物、预览/下载、工作区输出、文件生成

#### 二级功能分类 · 文件聚合
<a id="l2--文件聚合"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-FILE-001` | 会话文件聚合与列表 | P0 | `implemented` | [spec](../../specs/product/P4-FILE/spec.md#prd-file-001) | [CHG-B1-001](../../specs/changes/CHG-B1-001/spec.md)（AC 已改写为可判定） | [M11](../m11-contract.md) | — | [TC-P4-001](../../specs/test/P4-FILE/test-plan.md#tc-p4-001) | 会话右栏“文件”页签及文件类型筛选。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |
| `PRD-FILE-005` | 工作区目录与输出隔离 | P1 | `implemented` | [spec](../../specs/product/P4-FILE/spec.md#prd-file-005) | —（AC 已改写为可判定，CHG-B1-001） | [M11](../m11-contract.md) | — | [TC-P4-002](../../specs/test/P4-FILE/test-plan.md#tc-p4-002) | 文件页“工作区”及返回的预览和下载地址。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SessionFiles.tsx) |

#### 二级功能分类 · 上传与附件
<a id="l2--上传与附件"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-FILE-002` | 上传与附件 | P0 | `implemented` | [spec](../../specs/product/P4-FILE/spec.md#prd-file-002) | —（AC 已改写为可判定，CHG-B1-001） | [M8](../m8-contract.md) / [M11](../m11-contract.md) | — | [TC-P4-003](../../specs/test/P4-FILE/test-plan.md#tc-p4-003) | 输入框附件或会话文件页上传。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SessionFiles.tsx) |

#### 二级功能分类 · 交付物
<a id="l2--交付物"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-FILE-003` | 交付物卡片与列表 | P0 | `implemented` | [spec](../../specs/product/P4-FILE/spec.md#prd-file-003) | [FE-003](../../specs/FE-003-chat-capabilities/spec.md) / [FE-005](../../specs/FE-005-workbench/spec.md) / [CHG-B1-001](../../specs/changes/CHG-B1-001/spec.md)（AC 已改写为可判定） | [FE-003](../../specs/FE-003-chat-capabilities/spec.md) / [FE-005](../../specs/FE-005-workbench/spec.md) / [M11](../m11-contract.md) | — | [TC-P4-004](../../specs/test/P4-FILE/test-plan.md#tc-p4-004) | 工作台“交付物”的卡片、预览、下载和分页。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/WorkbenchDeliverables.tsx) |

#### 二级功能分类 · 预览与下载
<a id="l2--预览与下载"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-FILE-004` | 预览与下载 | P0 | `implemented` | [spec](../../specs/product/P4-FILE/spec.md#prd-file-004) | [FE-005](../../specs/FE-005-workbench/spec.md) / [CHG-B1-001](../../specs/changes/CHG-B1-001/spec.md)（AC 已改写为可判定） | [FE-005](../../specs/FE-005-workbench/spec.md) / [M11](../m11-contract.md) / [M12](../m12-contract.md) | — | [TC-P4-005](../../specs/test/P4-FILE/test-plan.md#tc-p4-005) | 文件行预览、PDF 新标签和下载。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SessionFiles.tsx) |

#### 二级功能分类 · 文件生成
<a id="l2--文件生成"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-FILE-006` | 文件生成（PDF/Office/图片） | P1 | `implemented` | [spec](../../specs/product/P4-FILE/spec.md#prd-file-006) | —（AC 已改写为可判定，CHG-B1-001） | [M12](../m12-contract.md) | — | [TC-P4-006](../../specs/test/P4-FILE/test-plan.md#tc-p4-006) | 聊天请求生成文件、审批卡、文件和交付物页。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/FileApprovals.tsx) |

### P5 · 记忆
<a id="p5"></a>

范围：条目/作用域、实体/关系、冲突、召回、向量/巩固、迁移

#### 二级功能分类 · 条目与作用域
<a id="l2--条目与作用域"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-MEM-001` | 记忆条目·作用域·搜索 | P1 | `implemented` | [spec](../../specs/product/P5-MEM/spec.md#prd-mem-001) | [CHG-LEGACY-P5-MEM](../../specs/changes/CHG-LEGACY-P5-MEM/spec.md) | [M3](../m3-contract.md) / [M21](../m21-memory-contract.md) | — | [TC-P5-001](../../specs/test/P5-MEM/test-plan.md#tc-p5-001) | 对话页“记忆”→条目，筛选作用域与关键词。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/memory/MemoryEntry.tsx) |
| `PRD-MEM-006` | 记忆迁移与索引 | P2 | `implemented` | [spec](../../specs/product/P5-MEM/spec.md#prd-mem-006) | [CHG-LEGACY-P5-MEM](../../specs/changes/CHG-LEGACY-P5-MEM/spec.md) | [M21](../m21-memory-contract.md) | — | [TC-P5-002](../../specs/test/P5-MEM/test-plan.md#tc-p5-002) | 记忆→迁移与索引，读取版本并重建。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/memory/MemoryOperations.tsx) |

#### 二级功能分类 · 实体与冲突
<a id="l2--实体与冲突"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-MEM-002` | 实体·关系·金字塔 | P1 | `implemented` | [spec](../../specs/product/P5-MEM/spec.md#prd-mem-002) | [CHG-LEGACY-P5-MEM](../../specs/changes/CHG-LEGACY-P5-MEM/spec.md) | [M21](../m21-memory-contract.md) | — | [TC-P5-003](../../specs/test/P5-MEM/test-plan.md#tc-p5-003) | 记忆→实体与关系，查看实体与金字塔。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/memory/MemoryEntry.tsx) |
| `PRD-MEM-003` | 冲突与争议保留 | P1 | `implemented` | [spec](../../specs/product/P5-MEM/spec.md#prd-mem-003) | [CHG-LEGACY-P5-MEM](../../specs/changes/CHG-LEGACY-P5-MEM/spec.md) | [M21](../m21-memory-contract.md) | — | [TC-P5-004](../../specs/test/P5-MEM/test-plan.md#tc-p5-004) | 记忆→争议，展开同一事项保留的各版本。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/memory/MemoryEntry.tsx) |

#### 二级功能分类 · 召回
<a id="l2--召回"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-MEM-004` | 召回 R1/R2 | P1 | `implemented` | [spec](../../specs/product/P5-MEM/spec.md#prd-mem-004) | [CHG-LEGACY-P5-MEM](../../specs/changes/CHG-LEGACY-P5-MEM/spec.md) | [M22](../m22-recall-contract.md) | — | [TC-P5-005](../../specs/test/P5-MEM/test-plan.md#tc-p5-005) | 记忆→召回，输入查询，读取模式、排序、引用。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/memory/MemoryOperations.tsx) |
| `PRD-MEM-005` | 向量召回与巩固 | P2 | `implemented` | [spec](../../specs/product/P5-MEM/spec.md#prd-mem-005) | [CHG-LEGACY-P5-MEM](../../specs/changes/CHG-LEGACY-P5-MEM/spec.md) | [M22](../m22-recall-contract.md) | — | [TC-P5-006](../../specs/test/P5-MEM/test-plan.md#tc-p5-006) | 记忆→向量与巩固，查看状态并巩固本会话。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/memory/MemoryOperations.tsx) |

### P6 · 团队与智能体
<a id="p6"></a>

范围：智能体 roster、团队/成员、模板/触发器、投影、内部隔离、任务板

#### 二级功能分类 · 智能体 roster
<a id="l2--智能体-roster"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-TEAM-001` | 智能体 roster 与模型 | P1 | `implemented` | [spec](../../specs/product/P6-TEAM/spec.md#prd-team-001) | [CHG-LEGACY-P6-TEAM](../../specs/changes/CHG-LEGACY-P6-TEAM/spec.md) | [TEAM](../team-contract.md) | — | [TC-P6-001](../../specs/test/P6-TEAM/test-plan.md#tc-p6-001) | 团队→智能体 roster 与模型。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/TeamHub.tsx) |

#### 二级功能分类 · 成员与隔离
<a id="l2--成员与隔离"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-TEAM-002` | 团队成员=子会话+负责人 | P1 | `implemented` | [spec](../../specs/product/P6-TEAM/spec.md#prd-team-002) | [CHG-LEGACY-P6-TEAM](../../specs/changes/CHG-LEGACY-P6-TEAM/spec.md) | [TEAM](../team-contract.md) | — | [TC-P6-002](../../specs/test/P6-TEAM/test-plan.md#tc-p6-002) | 团队→成员与隔离，创建成员并进入成员子会话。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/TeamHub.tsx) |
| `PRD-TEAM-005` | 团队内部消息隔离 | P0 | `implemented` | [spec](../../specs/product/P6-TEAM/spec.md#prd-team-005) | [CHG-LEGACY-P6-TEAM](../../specs/changes/CHG-LEGACY-P6-TEAM/spec.md) | [TEAM](../team-contract.md) | — | [TC-P6-003](../../specs/test/P6-TEAM/test-plan.md#tc-p6-003) | 团队成员之间发送内部消息及读取团队消息。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/TeamHub.tsx) |

#### 二级功能分类 · 模板与触发器
<a id="l2--模板与触发器"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-TEAM-003` | 团队模板·角色·触发器 | P1 | `implemented` | [spec](../../specs/product/P6-TEAM/spec.md#prd-team-003) | [CHG-LEGACY-P6-TEAM](../../specs/changes/CHG-LEGACY-P6-TEAM/spec.md) | [M10](../m10-contract.md) / [TEAM](../team-contract.md) | — | [TC-P6-004](../../specs/test/P6-TEAM/test-plan.md#tc-p6-004) | 团队模板编辑、应用和触发器执行。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/TeamHub.tsx) |

#### 二级功能分类 · 投影与任务板
<a id="l2--投影与任务板"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-TEAM-004` | 团队只读投影与对话创建 | P1 | `implemented` | [spec](../../specs/product/P6-TEAM/spec.md#prd-team-004) | [CHG-LEGACY-P6-TEAM](../../specs/changes/CHG-LEGACY-P6-TEAM/spec.md) | [TEAM](../team-contract.md) | — | [TC-P6-005](../../specs/test/P6-TEAM/test-plan.md#tc-p6-005) | 对话创建团队，团队页读取成员和交付物投影。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/TeamHub.tsx) |
| `PRD-TEAM-006` | 子代理并行与团队任务板 | P2 | `implemented` | [spec](../../specs/product/P6-TEAM/spec.md#prd-team-006) | [CHG-LEGACY-P6-TEAM](../../specs/changes/CHG-LEGACY-P6-TEAM/spec.md) | [M10](../m10-contract.md) | — | [TC-P6-006](../../specs/test/P6-TEAM/test-plan.md#tc-p6-006) | 团队→并行分派、任务板与取消。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/TeamHub.tsx) |

### P7 · 调度
<a id="p7"></a>

范围：定时任务、重跑、重复规则、失败/通知

#### 二级功能分类 · 任务与列表
<a id="l2--任务与列表"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-SCHED-001` | 定时任务 CRUD | P1 | `implemented` | [spec](../../specs/product/P7-SCHED/spec.md#prd-sched-001) | [CHG-LEGACY-P7-SCHED](../../specs/changes/CHG-LEGACY-P7-SCHED/spec.md) | [M13](../m13-contract.md) / [P7 UI contract](../../specs/changes/CHG-LEGACY-P7-SCHED/frontend.md) | N/A（页面级） | [TC-P7-001](../../specs/test/P7-SCHED/test-plan.md#tc-p7-001) | 调度页创建、编辑、暂停、启用、删除。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/ScheduleDashboard.tsx) |
| `PRD-SCHED-002` | 列表与下次运行时间 | P1 | `implemented` | [spec](../../specs/product/P7-SCHED/spec.md#prd-sched-002) | [CHG-LEGACY-P7-SCHED](../../specs/changes/CHG-LEGACY-P7-SCHED/spec.md) | [M13](../m13-contract.md) / [P7 UI contract](../../specs/changes/CHG-LEGACY-P7-SCHED/frontend.md) | N/A（页面级） | [TC-P7-002](../../specs/test/P7-SCHED/test-plan.md#tc-p7-002) | 调度列表查看状态、时区和下次运行。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/ScheduleDashboard.tsx) |

#### 二级功能分类 · 执行与幂等
<a id="l2--执行与幂等"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-SCHED-003` | 立即运行与幂等 | P1 | `implemented` | [spec](../../specs/product/P7-SCHED/spec.md#prd-sched-003) | [CHG-LEGACY-P7-SCHED](../../specs/changes/CHG-LEGACY-P7-SCHED/spec.md) | [M13](../m13-contract.md) / [P7 UI contract](../../specs/changes/CHG-LEGACY-P7-SCHED/frontend.md) | N/A（页面级） | [TC-P7-003](../../specs/test/P7-SCHED/test-plan.md#tc-p7-003) | 调度列表“立即运行”，或等待已设定时点。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/ScheduleDashboard.tsx) |

#### 二级功能分类 · 规则与时区
<a id="l2--规则与时区"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-SCHED-004` | 重复规则与时区 | P1 | `implemented` | [spec](../../specs/product/P7-SCHED/spec.md#prd-sched-004) | [CHG-LEGACY-P7-SCHED](../../specs/changes/CHG-LEGACY-P7-SCHED/spec.md) | [M13](../m13-contract.md) / [P7 UI contract](../../specs/changes/CHG-LEGACY-P7-SCHED/frontend.md) | N/A（页面级） | [TC-P7-004](../../specs/test/P7-SCHED/test-plan.md#tc-p7-004) | 调度表单设置时区、日历或 Cron 规则。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/ScheduleDashboard.tsx) |

#### 二级功能分类 · 失败与通知
<a id="l2--失败与通知"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-SCHED-005` | 失败·重试·通知 | P2 | `implemented` | [spec](../../specs/product/P7-SCHED/spec.md#prd-sched-005) | [CHG-LEGACY-P7-SCHED](../../specs/changes/CHG-LEGACY-P7-SCHED/spec.md) | [M13](../m13-contract.md) / [P7 UI contract](../../specs/changes/CHG-LEGACY-P7-SCHED/frontend.md) | N/A（页面级） | [TC-P7-005](../../specs/test/P7-SCHED/test-plan.md#tc-p7-005) | 调度任务的失败通知、关联会话和重试。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/ScheduleDashboard.tsx) |

### P8 · 设置与系统
<a id="p8"></a>

范围：模型/Provider、权限、外观、数据目录/备份、快捷键、能力管理；并含 `SYS` 的跨域边界。

#### 二级功能分类 · 模型与权限
<a id="l2--模型与权限"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-SET-001` | 模型与 Provider | P0 | `implemented` | [spec](../../specs/product/P8-SET/spec.md#prd-set-001) | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [M2](../m2-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P8-001](../../specs/test/P8-SET/test-plan.md#tc-p8-001) | 设置→模型与权限，选择并保存运行模型。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |
| `PRD-SET-002` | 权限·沙盒·审批 | P0 | `implemented` | [spec](../../specs/product/P8-SET/spec.md#prd-set-002) | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [M9](../m9-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P8-002](../../specs/test/P8-SET/test-plan.md#tc-p8-002) | 设置→模型与权限，选中会话并保存沙盒及审批。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |

#### 二级功能分类 · 外观与快捷键
<a id="l2--外观与快捷键"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-SET-003` | 外观·主题·语言 | P2 | `implemented` | [spec](../../specs/product/P8-SET/spec.md#prd-set-003) | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [Settings UI](../../specs/COMP-system-console/spec.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P8-003](../../specs/test/P8-SET/test-plan.md#tc-p8-003) | 设置→外观，选择主题、跟随系统或界面语言。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |
| `PRD-SET-005` | 快捷键·关于·版本 | P2 | `implemented` | [spec](../../specs/product/P8-SET/spec.md#prd-set-005) | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [Settings UI](../../specs/COMP-system-console/spec.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P8-004](../../specs/test/P8-SET/test-plan.md#tc-p8-004) | 设置→快捷键与关于，实际使用列表中的组合键。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |

#### 二级功能分类 · 数据与能力
<a id="l2--数据与能力"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-SET-004` | 数据目录·备份·恢复 | P1 | `implemented` | [spec](../../specs/product/P8-SET/spec.md#prd-set-004) | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [M1](../m1-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P8-005](../../specs/test/P8-SET/test-plan.md#tc-p8-005) | 设置→数据与能力，创建、下载、导入、暂存或撤回备份。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |
| `PRD-SET-006` | 能力管理（MCP/CLI/Skills/目录） | P2 | `implemented` | [spec](../../specs/product/P8-SET/spec.md#prd-set-006) | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [M9](../m9-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P8-006](../../specs/test/P8-SET/test-plan.md#tc-p8-006) | 设置→数据与能力→打开工具与能力。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |

#### 二级功能分类 · 安全与备份
<a id="l2--安全与备份"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-SYS-001` | 本地单用户与鉴权边界 | P0 | `implemented` | [spec](../../specs/product/P8-SET/spec.md#prd-sys-001) | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [M1](../m1-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P8-007](../../specs/test/P8-SET/test-plan.md#tc-p8-007) | 设置→安全与备份，查看“本机访问边界”。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |
| `PRD-SYS-002` | 权限 fail-closed | P1 | `implemented` | [spec](../../specs/product/P8-SET/spec.md#prd-sys-002) | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [M9](../m9-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P8-008](../../specs/test/P8-SET/test-plan.md#tc-p8-008) | 权限表单、待审批面板和工具执行端点。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |
| `PRD-SYS-004` | 数据备份·迁移·回滚 | P0 | `implemented` | [spec](../../specs/product/P8-SET/spec.md#prd-sys-004) | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [M1](../m1-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P8-009](../../specs/test/P8-SET/test-plan.md#tc-p8-009) | 设置→数据与能力；确认暂存后重启恢复/回滚。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |

#### 二级功能分类 · 运维与安装
<a id="l2--运维与安装"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-SYS-003` | 健康检查与运行时状态 | P1 | `implemented` | [spec](../../specs/product/P8-SET/spec.md#prd-sys-003) | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [M1](../m1-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P8-010](../../specs/test/P8-SET/test-plan.md#tc-p8-010) | 设置→运维与安装→刷新运行状态。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |
| `PRD-SYS-005` | 日志与审计 | P1 | `implemented` | [spec](../../specs/product/P8-SET/spec.md#prd-sys-005) | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [M9](../m9-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P8-011](../../specs/test/P8-SET/test-plan.md#tc-p8-011) | 设置→运维运行日志；安全与备份→系统与工具审计。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |
| `PRD-SYS-006` | 安装·升级·便携包 | P1 | `implemented` | [spec](../../specs/product/P8-SET/spec.md#prd-sys-006) | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [M1](../m1-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P8-012](../../specs/test/P8-SET/test-plan.md#tc-p8-012) | 设置→运维与安装下载便携包，原生安装/升级/回退入口。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |

### P9 · 工具与能力
<a id="p9"></a>

范围：工具注册/执行/审计、权限沙箱、Skills、MCP、CLI、联网、能力目录

#### 二级功能分类 · 工具运行时
<a id="l2--工具运行时"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-TOOL-001` | 工具注册·执行·审计 | P0 | `implemented` | [spec](../../specs/product/P9-TOOL/spec.md#prd-tool-001) | [CHG-LEGACY-P9-TOOL](../../specs/changes/CHG-LEGACY-P9-TOOL/spec.md) | [M9](../m9-contract.md) / [M20](../m20-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P9-001](../../specs/test/P9-TOOL/test-plan.md#tc-p9-001) | 工具与能力→注册项、运行、审批与审计。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |
| `PRD-TOOL-002` | 权限·审批·沙盒 | P0 | `implemented` | [spec](../../specs/product/P9-TOOL/spec.md#prd-tool-002) | [CHG-LEGACY-P9-TOOL](../../specs/changes/CHG-LEGACY-P9-TOOL/spec.md) | [M9](../m9-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P9-002](../../specs/test/P9-TOOL/test-plan.md#tc-p9-002) | 工具与能力→当前会话待审批，允许或拒绝。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |

#### 二级功能分类 · Skills 与 CLI
<a id="l2--skills-与-cli"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-TOOL-003` | Skills 发现与加载 | P1 | `implemented` | [spec](../../specs/product/P9-TOOL/spec.md#prd-tool-003) | [CHG-LEGACY-P9-TOOL](../../specs/changes/CHG-LEGACY-P9-TOOL/spec.md) | [M20](../m20-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P9-003](../../specs/test/P9-TOOL/test-plan.md#tc-p9-003) | 工具与能力→Skills，通过刷新发现并读内容。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |
| `PRD-TOOL-005` | CLI 工具白名单 | P1 | `implemented` | [spec](../../specs/product/P9-TOOL/spec.md#prd-tool-005) | [CHG-LEGACY-P9-TOOL](../../specs/changes/CHG-LEGACY-P9-TOOL/spec.md) | [M20](../m20-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P9-004](../../specs/test/P9-TOOL/test-plan.md#tc-p9-004) | 工具与能力→CLI，在已注册项目中调用。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |

#### 二级功能分类 · 外部能力
<a id="l2--外部能力"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-TOOL-004` | MCP 接入 | P2 | `implemented` | [spec](../../specs/product/P9-TOOL/spec.md#prd-tool-004) | [CHG-LEGACY-P9-TOOL](../../specs/changes/CHG-LEGACY-P9-TOOL/spec.md) | [MCP contract](../../specs/COMP-system-console/spec.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P9-005](../../specs/test/P9-TOOL/test-plan.md#tc-p9-005) | 工具与能力→MCP 连接状态、检查及启停。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |
| `PRD-TOOL-006` | 联网搜索与抓取 | P1 | `implemented` | [spec](../../specs/product/P9-TOOL/spec.md#prd-tool-006) | [CHG-LEGACY-P9-TOOL](../../specs/changes/CHG-LEGACY-P9-TOOL/spec.md) | [M12](../m12-contract.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P9-006](../../specs/test/P9-TOOL/test-plan.md#tc-p9-006) | 工具与能力→联网搜索或网页抓取，授权后运行。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |

#### 二级功能分类 · 能力目录
<a id="l2--能力目录"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-TOOL-007` | 能力目录 L0–L3 | P2 | `implemented` | [spec](../../specs/product/P9-TOOL/spec.md#prd-tool-007) | [CHG-LEGACY-P9-TOOL](../../specs/changes/CHG-LEGACY-P9-TOOL/spec.md) | [catalog contract](../../specs/COMP-system-console/spec.md) | [SystemConsole](../../specs/COMP-system-console/spec.md) | [TC-P9-007](../../specs/test/P9-TOOL/test-plan.md#tc-p9-007) | 工具与能力→分类、分页、详情及运行入口。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/SystemConsole.tsx) |

### P10 · 指标
<a id="p10"></a>

范围：系统/任务/延迟指标、时间窗、明细、导出

#### 二级功能分类 · 性能与质量
<a id="l2--性能与质量"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-METRIC-001` | 系统性能指标 | P1 | `implemented` | [spec](../../specs/product/P10-METRIC/spec.md#prd-metric-001) | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) / [M1](../m1-contract.md) | — | [TC-P10-001](../../specs/test/P10-METRIC/test-plan.md#tc-p10-001) | 工作台→指标仪表盘，用量与系统性能。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |
| `PRD-METRIC-002` | 任务质量指标 | P1 | `implemented` | [spec](../../specs/product/P10-METRIC/spec.md#prd-metric-002) | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) / [M18](../m18-contract.md) | — | [TC-P10-002](../../specs/test/P10-METRIC/test-plan.md#tc-p10-002) | 工作台→任务质量及零样本状态。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |

#### 二级功能分类 · 延迟与窗口
<a id="l2--延迟与窗口"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-METRIC-003` | 延迟 p50/p90 | P1 | `implemented` | [spec](../../specs/product/P10-METRIC/spec.md#prd-metric-003) | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) / [M1](../m1-contract.md) | — | [TC-P10-003](../../specs/test/P10-METRIC/test-plan.md#tc-p10-003) | 工作台→延迟和首 token 的 p50/p90。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |
| `PRD-METRIC-004` | 7/30 天窗口与 partial | P1 | `implemented` | [spec](../../specs/product/P10-METRIC/spec.md#prd-metric-004) | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) / [M1](../m1-contract.md) | — | [TC-P10-004](../../specs/test/P10-METRIC/test-plan.md#tc-p10-004) | 工作台→时间窗口，切换 7/30 天并看今日未完整。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |

#### 二级功能分类 · 明细与导出
<a id="l2--明细与导出"></a>

| PRD | 功能点 | P | 状态 | 产品 spec | CHANGE | 开发 | COMP | TEST | 实际入口与实现依据 |
|---|---|---|---|---|---|---|---|---|---|
| `PRD-METRIC-005` | 明细表与口径说明 | P1 | `implemented` | [spec](../../specs/product/P10-METRIC/spec.md#prd-metric-005) | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) / [M1](../m1-contract.md) | — | [TC-P10-005](../../specs/test/P10-METRIC/test-plan.md#tc-p10-005) | 工作台→按日/会话等明细表，横向查看。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |
| `PRD-METRIC-006` | 导出·对比·告警 | P2 | `implemented` | [spec](../../specs/product/P10-METRIC/spec.md#prd-metric-006) | [CHG-LEGACY-P10-METRIC](../../specs/changes/CHG-LEGACY-P10-METRIC/spec.md#p10-current-prd-ac) | [P10-006 前后端契约](../../specs/changes/CHG-LEGACY-P10-METRIC/frontend.md) / [backend](../../specs/changes/CHG-LEGACY-P10-METRIC/backend.md) | [FE-008 增量组件契约](../../specs/FE-008-metrics-dashboard/spec.md#p10-metric-006-addendum) | [TC-P10-006](../../specs/test/P10-METRIC/test-plan.md#tc-p10-006) | 工作台→导出 CSV、周期对比和阈值告警。[实现源码](https://github.com/YJM1024/simo/blob/19949bd07fb52b5f089bb0643553885c12f90fc1/frontend/src/components/library.tsx) |


## 4. 功能分类的职责范围
<a id="4-域边界"></a>

- **P1 会话与消息**：会话容器 + 消息 + 同步；子会话不是 Task，父会话只维护 `childSessionIds`。
- **P2 任务与执行**：Task 是会话内最小执行单元；复杂度/确认/子会话规则以 `docs/task-complexity.md` 为项目事实。
- **P3 工作台与视图**：工作台只做入口/汇总，不自造指标口径；自定义视图是渲染契约，不是新数据源。
- **P4 文件与交付物**：文件生命周期归本域；预览/下载/工作区隔离必须可验证，不能只靠“后端有路由”。
- **P5 记忆**：召回/实体/冲突/巩固；实验能力必须标注，不得默认开启并宣称稳定。
- **P6 团队与智能体**：成员=子会话+负责人；内部消息隔离是安全边界，不是 UI 折叠。
- **P7 调度**：定时/重跑/时区/失败通知；失败路径必须有产品规则。
- **P8 设置与系统**：配置入口与安全边界；权限判定在服务端，前端隐藏按钮不等于授权。
- **P9 工具与能力**：工具执行/审计/沙箱/外部能力；能力目录是发现层，不是执行层。
- **P10 指标**：口径、窗口、明细、导出；不展示假 0，未完整数据标 partial。

## 5. 维护规则

1. 新功能先加 PRD 到本树与对应产品域 spec，再开 `specs/changes/<CHG>/`；无产品 spec 不开工。
2. 功能点改名不改 ID；废弃标 `deprecated`，不删除行。
3. 功能点按同一候选的验收证据更新状态。发现缺项就在 `SPEC-GAP.md` 记明条件、影响和版本。补齐后由独立验收核对实际入口、全部适用验收标准和已知问题，再回写功能点与追溯表，并保留上一版结论。
4. 本树不写实现细节；组件/接口细节放 COMP、变更开发 spec 与契约文档。
5. 产品 spec 已存在，链接必须是 `../../specs/product/<域>/spec.md#prd-...` 稳定锚点。

## 6. 历史实现快照
<a id="tree-snapshot-20261204"></a>

本产品登记 10 个一级功能分类、41 个二级功能分类、73 个功能点。下表保留 2026-12-04 按各规格回写的实现状态。在后续正式候选 ca79ecb 中，73 个功能点均有主路径原件，62 个功能点的全部编号验收标准有完整证据，合计 200/213。分类通用的键盘、布局、权限和真实环境条件另按测试计划核验。[十个一级功能分类验收索引](../../specs/test/ten-domain-acceptance.md)

**2026-12-12 候选核验。** 合并主线 `940cddc` 的 macOS 和 Windows 浏览器各有 312 项观察记录。macOS 的真实时钟另外复现了 `AC-CONV-009-18` 超出十秒提醒窗口，Windows Go 两次整轮有不同超时。阶段一候选 `d1b7d19` 已在 macOS 真实时钟复核到期后约 4.1 秒出现提醒，Windows 维护包首次核验发现八个归档文件的行尾与 Git 原件不同。按后续同版独立验收回写。阶段二对动作幂等、审批和会话授权到期的核验归属工具与权限相关功能点，独立于 213 条编号验收标准。[阶段一 CI](https://github.com/YJM1024/simo/actions/runs/48939779697) · [Windows 浏览器与安装](https://github.com/YJM1024/simo/actions/runs/48939779782)

| 一级功能分类 | 名称 | 技术域码 | 二级功能分类数 | 功能点数 | implemented | partial | unimplemented | 产品 spec | TEST |
|---|---|---|---:|---:|---:|---:|---:|---|---|
| [`P1`](#p1) | 会话与消息 | `CONV`/`SYNC` | 6 | 14 | 13 | 1 | 0 | [spec](../../specs/product/P1-CONV/spec.md) | [test](../../specs/test/P1-CONV/test-plan.md) |
| [`P2`](#p2) | 任务与执行 | `TASK` | 3 | 6 | 4 | 2 | 0 | [spec](../../specs/product/P2-TASK/spec.md) | [test](../../specs/test/P2-TASK/test-plan.md) |
| [`P3`](#p3) | 工作台与视图 | `WORK` | 4 | 5 | 3 | 2 | 0 | [spec](../../specs/product/P3-WORK/spec.md) | [test](../../specs/test/P3-WORK/test-plan.md) |
| [`P4`](#p4) | 文件与交付物 | `FILE` | 5 | 6 | 1 | 5 | 0 | [spec](../../specs/product/P4-FILE/spec.md) | [test](../../specs/test/P4-FILE/test-plan.md) |
| [`P5`](#p5) | 记忆 | `MEM` | 3 | 6 | 1 | 5 | 0 | [spec](../../specs/product/P5-MEM/spec.md) | [test](../../specs/test/P5-MEM/test-plan.md) |
| [`P6`](#p6) | 团队与智能体 | `TEAM` | 4 | 6 | 6 | 0 | 0 | [spec](../../specs/product/P6-TEAM/spec.md) | [test](../../specs/test/P6-TEAM/test-plan.md) |
| [`P7`](#p7) | 调度 | `SCHED` | 4 | 5 | 5 | 0 | 0 | [spec](../../specs/product/P7-SCHED/spec.md) | [test](../../specs/test/P7-SCHED/test-plan.md) |
| [`P8`](#p8) | 设置与系统 | `SET`/`SYS` | 5 | 12 | 12 | 0 | 0 | [spec](../../specs/product/P8-SET/spec.md) | [test](../../specs/test/P8-SET/test-plan.md) |
| [`P9`](#p9) | 工具与能力 | `TOOL` | 4 | 7 | 7 | 0 | 0 | [spec](../../specs/product/P9-TOOL/spec.md) | [test](../../specs/test/P9-TOOL/test-plan.md) |
| [`P10`](#p10) | 指标 | `METRIC` | 3 | 6 | 6 | 0 | 0 | [spec](../../specs/product/P10-METRIC/spec.md) | [test](../../specs/test/P10-METRIC/test-plan.md) |
| **合计** | — | 12 个技术域码 | **41** | **73** | **58** | **15** | **0** | **10/10** | **10/10** |

> 2026-12-04 状态按当日域规格回写：P1-CONV-011 与 P3-WORK-005 为 partial，P5-MEM-006 为 implemented；P8/P9 分别为 12/0/0 与 7/0/0。TREE 的 73 项实现状态合计 **58 / 15 / 0**（implemented / partial / unimplemented）。追溯覆盖是独立轴，见 [TRACEABILITY](TRACEABILITY.md)。正式审阅候选 `ca79ecb` 的 P1 任一前置启动通过 500 毫秒门槛，macOS 和 Windows 系统 Chrome 实测 11、54 毫秒。历史候选 2c7552e 的 Windows 原生四轮重载执行回调最高 330.893 毫秒。[十域验收原件索引](../../specs/test/ten-domain-acceptance.md)
>
> P2 的 R5 历史记录为 31 条 AC 通过。11 月 27 日的后续复核把六项分为四项已实现、两项部分实现（TASK-004、TASK-006）。当前 backlog 仅收录仍标为 `unimplemented` 的条目；历史清单见 [BACKLOG](BACKLOG.md)。[复核明细](SPEC-GAP.md#domain-task) · [R5 原始记录](../../specs/speckit/task-domain/evidence.md)
