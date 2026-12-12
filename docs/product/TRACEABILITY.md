# 司墨产品追溯矩阵（TRACEABILITY）

> 历史追溯记录（2026-12-04）。按当时73行统计，54 covered / 19 partial / 0 gap；P7–P10 以冻结候选 `1a8c67c2fab14108fa708358ed0d0d02a5739f9c` 的独立证据更新。该候选 macOS 浏览器 312/312、Windows 311/312；唯一未通过为 P1 依赖任务 500ms 启动 SLO，待修复后新候选复验。Windows 安装/升级/回退同 SHA 全通过。正式证据索引：[`ten-domain-acceptance.md`](../../specs/test/ten-domain-acceptance.md)。历史回写见下方带日期的记录。
> 核心三列：**PRD → CHANGE → TEST**；另附覆盖状态与缺口，避免“有链接=已覆盖”。
> 产品树：[`TREE.md`](TREE.md)；ID 规则：[`ID-SPEC.md`](ID-SPEC.md)；缺口：[`SPEC-GAP.md`](SPEC-GAP.md)。

## 本次产品源码与追溯

当前实现按[功能树](TREE.md#2-域总览)逐点查阅。下文历史 `covered / partial / gap` 衡量设计、变更、测试与执行证据的关联。2026-12-04 的54／19／0仍保留；后继产品的实现与正式验收各有独立记录。[第3节](#3-prd--change--test)提供73个功能点的追溯键。第二阶段已测候选绑定产品源码 `19949bd07fb52b5f089bb0643553885c12f90fc1`。[当前验收索引](../../specs/test/ten-domain-acceptance.md#qualification-20261212)

## 1. 覆盖定义

以上 54/19 是 2026-12-04 对规格、变更、实现、组件、任务和执行材料的登记。后续正式候选 ca79ecb 的功能验收覆盖 73 个功能点、213 条编号验收标准，其中 200 条完整。60 条关键均完整。PRD-CONV-011 的六条有完整映射，复用的并发和重开数据库另有 macOS 原生实证。各功能的最新已签行为和材料链分别维护。[十个一级功能分类验收索引](../../specs/test/ten-domain-acceptance.md)

| 状态 | 判定 |
|---|---|
| `covered` | 产品 spec + 变更 + 开发 spec + 组件（如适用）+ 任务卡 + TEST + **执行证据** 齐全 |
| `partial` | 有部分 spec/实现/测试线索，但缺产品 AC、域测试证据或某侧开发 spec |
| `gap` | 无产品 spec，或无可执行 TEST/证据；骨架测试计划本身不算覆盖 |
| `n/a` | 确实不适用，且理由已写；不得用 n/a 掩盖缺口 |

## 2. 2026-12-04 追溯覆盖快照

| 域 | PRD | covered | partial | gap | 产品 spec | TEST |
|---|---:|---:|---:|---:|---|---|
| [`P1`](#p1) | 14 | 13 | 1 | 0 | [spec](../../specs/product/P1-CONV/spec.md) | [test](../../specs/test/P1-CONV/test-plan.md) |
| [`P2`](#p2) | 6 | 0 | 6 | 0 | [spec](../../specs/product/P2-TASK/spec.md) | [test](../../specs/test/P2-TASK/test-plan.md) |
| [`P3`](#p3) | 5 | 0 | 5 | 0 | [spec](../../specs/product/P3-WORK/spec.md) | [test](../../specs/test/P3-WORK/test-plan.md) |
| [`P4`](#p4) | 6 | 5 | 1 | 0 | [spec](../../specs/product/P4-FILE/spec.md) | [test](../../specs/test/P4-FILE/test-plan.md) |
| [`P5`](#p5) | 6 | 0 | 6 | 0 | [spec](../../specs/product/P5-MEM/spec.md) | [test](../../specs/test/P5-MEM/test-plan.md) |
| [`P6`](#p6) | 6 | 6 | 0 | 0 | [spec](../../specs/product/P6-TEAM/spec.md) | [test](../../specs/test/P6-TEAM/test-plan.md) |
| [`P7`](#p7) | 5 | 5 | 0 | 0 | [spec](../../specs/product/P7-SCHED/spec.md) | [test](../../specs/test/P7-SCHED/test-plan.md) |
| [`P8`](#p8) | 12 | 12 | 0 | 0 | [spec](../../specs/product/P8-SET/spec.md) | [test](../../specs/test/P8-SET/test-plan.md) |
| [`P9`](#p9) | 7 | 7 | 0 | 0 | [spec](../../specs/product/P9-TOOL/spec.md) | [test](../../specs/test/P9-TOOL/test-plan.md) |
| [`P10`](#p10) | 6 | 6 | 0 | 0 | [spec](../../specs/product/P10-METRIC/spec.md) | [test](../../specs/test/P10-METRIC/test-plan.md) |
| **合计** | **73** | **54** | **19** | **0** | **10/10** | **10/10** |

> 覆盖状态按本表定义独立于实现状态：`partial` 表示已有产品/测试/执行线索但完整产物链或 AC 执行仍未齐；没有可执行 TEST 或执行证据的项才保留 `gap`。P1 的 011 在该快照登记为 partial；当时记录的500ms依赖任务启动问题后来有真实两端样本，其他复用和重启条件按对应候选核实。P2/P3/P5 仍有部分产物链或 AC 缺口。P7/P8/P9/P10 的六类产物映射及同 SHA 独立验收已齐，分别为 10/10、24/24、14/14、12/12 AC full，四域 PRD 行标记 covered。P4 v11 同 SHA 双平台矩阵有 30/31 full、1 partial，五项产物链齐全的 PRD 标记 covered，FILE-006 保留 partial。

> 说明：10 份 test-plan 原为骨架；2026-11-20 已回写 69 个前端单测、11 个 CDP E2E 与 223 个后端测试的**部分执行证据**（见 §2.1）。2026-11-23 补入 `PRD-CONV-009`（会话内任务与编排）；2026-11-26 该 PRD 交付并签发后，全仓覆盖为 **13 covered / 37 partial / 22 gap**，P1 为 **13 / 0 / 0**：P1 原有的 12 个 PRD 具备可复现证据链，全部为 covered（`CONV-005` 停止机制由 `stop_upstream_test.go` 假上游证明，`CONV-006` 由 `IME-EVIDENCE-20261122.md` 的 CDP 合成组合态补证，`CONV-008` 真机 304 由第八轮验收补齐）；33 条既有 AC = 33 pass / 0 partial。2026-11-26 `PRD-CONV-009` 完成交付并签发，26 条 AC 全部 pass（560 条断言），升 covered。其余 9 域维持原口径，不能因“用例跑过一部分”升级。
>
> 2026-11-21 补充（第 2 次证据回写）：前端单测 69→**115/115**、后端 **246** 个顶层测试、E2E **19/19×2** 已按真实用例回写进 `specs/test/P1-CONV/test-plan.md` 与 [`CONV-CLOSURE.md`](CONV-CLOSURE.md)；用例口径 **4 pass / 9 partial / 2 missing**（TC-009 升 partial、E1 升 pass），P1 覆盖口径**维持 0/12/1**（2026-11-21 历史口径；2026-11-22 P1 收口后为 12/0/0，SYNC-005 已移除）。
>
> 2026-11-21 补充：P1 已建立 5 个正式变更包 `CHG-CONV-001..005`（会话管理 / 消息与渲染 / 输入与发送 / 多标签与同步 / 未读与通知），并新增缺口总账 [`CONV-CLOSURE.md`](CONV-CLOSURE.md)。六类产物已补齐；31 条有效 AC 全 pass、SYNC-005 两条仅登记，但逐 PRD 仍待验收签字或组件签收，覆盖口径**维持 0/12/1**，不升级任何 P1 PRD（2026-11-21 历史口径；2026-11-22 P1 收口后为 12 covered / 0 conditional / 0 gap，SYNC-005 已移除）。
>
> 2026-11-20 补充：P1–P4、P10 的 35 个 PRD 已建立域级 legacy 归档包 `CHG-LEGACY-P1-CONV`、`CHG-LEGACY-P2-TASK`、`CHG-LEGACY-P3-WORK`、`CHG-LEGACY-P4-FILE`、`CHG-LEGACY-P10-METRIC`；CHANGE 列保留原 FE/COMP 映射并追加包链接。legacy 包只表示“可追溯归档”，不改变 covered/partial/gap，也不代表六类产物闭环。

## 2.1 截至 2026-11-26 的执行证据（历史快照）

证据详情：前端 [`../testing/EVIDENCE-20261120.md`](../testing/EVIDENCE-20261120.md)、2026-11-21 回传（115/115，报告未落 docs）；后端 [`../testing/BACKEND-EVIDENCE-20261120.md`](../testing/BACKEND-EVIDENCE-20261120.md)、2026-11-21 回传（246 顶层）；E2E runner 说明：[`../../specs/test/e2e/README.md`](../../specs/test/e2e/README.md)；停止机制：[`../testing/STOP-UPSTREAM-EVIDENCE-20261122.md`](../testing/STOP-UPSTREAM-EVIDENCE-20261122.md)；停止定向与幂等：[`../testing/STOP-EVIDENCE-2-20261122.md`](../testing/STOP-EVIDENCE-2-20261122.md)；IME：[`../testing/IME-EVIDENCE-20261122.md`](../testing/IME-EVIDENCE-20261122.md)；投影：[`../testing/ACCEPT-CONV-8-20261122.md`](../testing/ACCEPT-CONV-8-20261122.md)；后端全量日志：`backend/.tmp/final-backend.log`。

| 域 | 已回写的部分证据 | 覆盖判定 | 不能升级的原因 |
|---|---|---|---|
| P1 会话与消息 | 前端 243/243（26.45s，0 skip）；后端全量 EXIT=0（16 个有测试的包全部 ok，另 10 个包无测试文件，`cmd/simo` 253.124s，日志 `backend/.tmp/final-backend.log`），定向 stop 2.07s、chat 整包 3.139s、停止上游 8.059s；E2E 19/19×2（01–16，07 OOS）；用例 33 条 AC = 33 通过 / 0 部分，SYNC-005 已移除、无 blocked 登记 | 已 13/0/0 | 2026-11-22 收口：12 个 PRD 判 covered；`PRD-CONV-006` 由 CDP 合成组合态补证（`IME-EVIDENCE-20261122.md`）；`PRD-CONV-005` 停止机制由 `stop_upstream_test.go` 假上游证明（10ms 取消、delta 0、idle 在 retracted 之后）；`PRD-CONV-008` 真机 304。2026-11-26 `PRD-CONV-009` 交付并签发：26 条 AC 全部 pass、560 条断言，升 covered |
| P2 任务与执行 | 31 条 AC 脚本、RightPanel 6 展示层、E2E 06 定位 | 仍 0/0/6（实现轴 4/2/0） | 31 条 AC 已于 2026-11-27 执行（542 条断言），但 P2 无变更包与四列开发 spec，覆盖轴不升级；004/006 仍 partial |
| P3 工作台与视图 | LibraryUtilities 2、App 工作台指标、RightPanel/E2E 07 | 仍 0/4/1 | WORK-005 未实现；真实 usage/每日聚合/最近活动未覆盖 |
| P4 文件与交付物 | RightPanel 交付物、E2E 07 下载 | 仍 0/2/4 | 上传/隔离/预览/PDF/Office 未覆盖 |
| P5–P9 | 后端 246/246 PASS（16 package with tests，0 skip）；P5 记忆、P6 团队、P7 调度、P8 设置/系统、P9 工具均有直接测试 | 仍 0/26/10 | 产品 AC/change 包/前端/权限/异常未齐；PASS 只证明既有测试通过 |
| P10 指标 | MetricsDashboard 9、App 工作台指标 | 仍 0/5/1 | 006 导出/对比/告警未实现；真实后端聚合未覆盖 |
| **合计** | 115 单测 + 19 E2E + 246 后端测试 | **13/37/22** | P1 为 13/0/0（12 个既有 PRD 与 `PRD-CONV-009` 均已收口）；其余 9 域的证据仍只到“部分用例/部分 AC”，未到 PRD 覆盖 |

> 结论：本轮把“没有任何执行证据”推进为“前端、E2E 与 P5–P9 后端均有用例级证据”。P1 原有的 12 个 PRD 已于 2026-11-22 收口（12 covered / 0 partial / 0 gap，33 条 AC 全 pass），停止机制、IME、消息定向与投影真机 304 均已补证；2026-11-23 新增 `PRD-CONV-009`（会话内任务与编排），2026-11-26 交付并签发（26 条 AC 全部 pass、560 条断言），P1 计 13/0/0，全仓 13/37/22。其余 9 域 covered/partial/gap 判定未变，后续仍须按 change 包补齐六类产物才允许逐项升级。

## 3. PRD → CHANGE → TEST

本节保留稳定编号及12月4日的材料链结论。现行实现及可运行入口逐项列于[功能树](TREE.md#3-l2--l3-功能点)。

### P1 · 会话与消息
<a id="p1"></a>

| PRD | 名称 | CHANGE | TEST | 覆盖 | 缺口 |
|---|---|---|---|---|---|
| `PRD-CONV-001` | 会话树与主会话 | [CHG-CONV-001](../../specs/changes/CHG-CONV-001/spec.md) / [FE-003](../../specs/FE-003-chat-capabilities/spec.md) / [CHG-LEGACY-P1-CONV](../../specs/changes/CHG-LEGACY-P1-CONV/spec.md) | [TC-P1-001](../../specs/test/P1-CONV/test-plan.md#tc-p1-001) | `covered` | 已闭环（2026-11-22）：六类产物齐，AC 全 pass（含主会话保护、置顶同级排序）；部署验证归整线出口。 |
| `PRD-CONV-002` | 会话生命周期 | [CHG-CONV-001](../../specs/changes/CHG-CONV-001/spec.md) / [FE-001](../../specs/FE-001-frontend-rebuild/spec.md) / [FE-003](../../specs/FE-003-chat-capabilities/spec.md) / [FE-004](../../specs/FE-004-first-run-empty/spec.md) / [CHG-LEGACY-P1-CONV](../../specs/changes/CHG-LEGACY-P1-CONV/spec.md) | [TC-P1-002](../../specs/test/P1-CONV/test-plan.md#tc-p1-002) | `covered` | 已闭环（2026-11-22）：创建/重命名/归档/恢复有集成 + 后端契约 + E2E 08/09/10，AC 全 pass（含失败反馈与重试）；删除为显式非目标。 |
| `PRD-CONV-003` | 会话搜索与未读 | [CHG-CONV-001](../../specs/changes/CHG-CONV-001/spec.md) / [CHG-CONV-005](../../specs/changes/CHG-CONV-005/spec.md) / [FE-003](../../specs/FE-003-chat-capabilities/spec.md) / [CHG-LEGACY-P1-CONV](../../specs/changes/CHG-LEGACY-P1-CONV/spec.md) | [TC-P1-003](../../specs/test/P1-CONV/test-plan.md#tc-p1-003) | `covered` | 已闭环（2026-11-22）：标题搜索/失败态/未读（由 SYNC-004 承接）AC 全 pass；正文搜索仍为 P2 非目标。 |
| `PRD-CONV-004` | 消息流与渲染 | [CHG-CONV-002](../../specs/changes/CHG-CONV-002/spec.md) / [FE-001](../../specs/FE-001-frontend-rebuild/spec.md) / [FE-003](../../specs/FE-003-chat-capabilities/spec.md) / [COMP-message-colors](../../specs/COMP-message-colors/spec.md) / [CHG-LEGACY-P1-CONV](../../specs/changes/CHG-LEGACY-P1-CONV/spec.md) | [TC-P1-004](../../specs/test/P1-CONV/test-plan.md#tc-p1-004) | `covered` | 已闭环（2026-11-22）：18/18 + 后端 category 14+5 + E2E 01a/02；表格渲染子句已关闭；消息纯度无独立 AC。 |
| `PRD-CONV-007` | 祖先消息整级加载 | [CHG-CONV-002](../../specs/changes/CHG-CONV-002/spec.md) / [FE-007](../../specs/FE-007-ancestor-messages/spec.md) / [COMP-timeline-groups](../../specs/COMP-timeline-groups/spec.md) / [COMP-timeline-tip](../../specs/COMP-timeline-tip/spec.md) / [CHG-LEGACY-P1-CONV](../../specs/changes/CHG-LEGACY-P1-CONV/spec.md) | [TC-P1-005](../../specs/test/P1-CONV/test-plan.md#tc-p1-005) | `covered` | 已闭环（2026-11-22）：集成 5 条祖先用例 + E2E 04a–04d + prepend 锚定；时间轴命中由 [ACCEPT-CONV-6](../testing/ACCEPT-CONV-6-20261122.md) 真机判 pass。 |
| `PRD-CONV-008` | 右栏会话投影 | [CHG-CONV-006](../../specs/changes/CHG-CONV-006/proposal.md) | [TC-P1-CONV-008](../../specs/test/P1-CONV/test-plan.md#tc-p1-conv-008) | `covered` | 已闭环（2026-11-22）：`AC-CONV-008-04` 真机 spec-projection 200→304（ETag `spec-c5a2d772dd1d5d88`、304 空体，见 [ACCEPT-CONV-8](../testing/ACCEPT-CONV-8-20261122.md)）；`AC-CONV-008-03` 375 四态截图已补；`AC-CONV-008-05` 的 G18 负路径仍缺断言，不阻塞该条。 |
| `PRD-CONV-005` | 发送·流式·断线重连 | [CHG-CONV-003](../../specs/changes/CHG-CONV-003/spec.md) / [FE-002](../../specs/FE-002-chat-robustness/spec.md) / [CHG-LEGACY-P1-CONV](../../specs/changes/CHG-LEGACY-P1-CONV/spec.md) | [TC-P1-006](../../specs/test/P1-CONV/test-plan.md#tc-p1-006) | `covered` | 已闭环（2026-11-22）：`AC-CONV-005-01/02` 判 pass；停止按 `messageId` 定向（`stop_interrupt_test.go:32`、`:402`），停止机制由 `stop_upstream_test.go` 假上游证明（停止后 10ms 上游 context 取消、之后 `reply.delta`/`message.delta` 为 0、`idle` 在 `retracted` 之后，`STOP-UPSTREAM-EVIDENCE-20261122.md`）；发送幂等已实现（`idempotency.go`，`p1_conv_chat_idempotency_test.go` 7 条 pass）。环境限制：真实厂商 403、跨标签双 WS、断网 e2e 不进判据。 |
| `PRD-CONV-006` | Composer 输入与快捷键 | [CHG-CONV-003](../../specs/changes/CHG-CONV-003/spec.md) / [FE-006](../../specs/FE-006-chat-experience/spec.md) / [COMP-composer-send-mode](../../specs/COMP-composer-send-mode/spec.md) / [CHG-LEGACY-P1-CONV](../../specs/changes/CHG-LEGACY-P1-CONV/spec.md) | [TC-P1-007](../../specs/test/P1-CONV/test-plan.md#tc-p1-007) | `covered` | 已闭环（2026-11-22）：`AC-CONV-006-02` 由 CDP `Input.imeSetComposition` 五点验证转 pass（`IME-EVIDENCE-20261122.md`、两张截图）；其余 10/10 + 新增 5 条 + E2E 03 均 pass；物理输入法未覆盖只作环境限制。 |
| `PRD-SYNC-001` | WS 连接与重连 | [CHG-CONV-004](../../specs/changes/CHG-CONV-004/spec.md) / [FE-002](../../specs/FE-002-chat-robustness/spec.md) / [CHG-LEGACY-P1-CONV](../../specs/changes/CHG-LEGACY-P1-CONV/spec.md) | [TC-P1-008](../../specs/test/P1-CONV/test-plan.md#tc-p1-008) | `covered` | 已闭环（2026-11-22）：后端生命周期/多客户端/since/错误帧 4 条 + 前端重连集成 + E2E 02 均 pass。 |
| `PRD-SYNC-002` | 多标签 active/ancestor/read cursor | [CHG-CONV-004](../../specs/changes/CHG-CONV-004/spec.md) / [FE-009](../../specs/FE-009-web-multitab/spec.md) / [CHG-LEGACY-P1-CONV](../../specs/changes/CHG-LEGACY-P1-CONV/spec.md) | [TC-P1-009](../../specs/test/P1-CONV/test-plan.md#tc-p1-009) | `covered` | 已闭环（2026-11-22）：BroadcastChannel 单测 6 条 + E2E 13；未读游标由 SYNC-004 承接并通过。 |
| `PRD-SYNC-003` | 发送模式/设置跨标签同步 | [CHG-CONV-004](../../specs/changes/CHG-CONV-004/spec.md) / [FE-006](../../specs/FE-006-chat-experience/spec.md) / [COMP-composer-send-mode](../../specs/COMP-composer-send-mode/spec.md) / [CHG-LEGACY-P1-CONV](../../specs/changes/CHG-LEGACY-P1-CONV/spec.md) | [TC-P1-010](../../specs/test/P1-CONV/test-plan.md#tc-p1-010) | `covered` | 已闭环（2026-11-22）：单标签持久化 + E2E 13 多标签发送模式均 pass。 |
| `PRD-SYNC-004` | 未读与已读游标 | [CHG-CONV-005](../../specs/changes/CHG-CONV-005/spec.md)（剩余范围） / [FE-003](../../specs/FE-003-chat-capabilities/spec.md) / [CHG-LEGACY-P1-CONV](../../specs/changes/CHG-LEGACY-P1-CONV/spec.md) | [TC-P1-011](../../specs/test/P1-CONV/test-plan.md#tc-p1-011) | `covered` | 已闭环（2026-11-22）：AC-SYNC-004-01/02/03 全 pass（未读持久化）；CHG-CONV-005 中原 SYNC-005 范围已移除。 |
| `PRD-CONV-009` | 会话内任务与编排 | [CHG-CONV-007](../../specs/changes/CHG-CONV-007/proposal.md) | [TC-P1-CONV-009](../../specs/test/P1-CONV/test-plan.md#tc-p1-conv-009) | `covered` | 已闭环（2026-11-26）：26 条 AC 全部 pass、560 条断言，五道门禁本包全绿，真机 16/16；验收报告 [ACCEPT-CONV-007-R5](../testing/ACCEPT-CONV-007-R5-20261126.md)，复盘 [RETRO-CHG-CHG-CONV-007](../plan/RETRO-CHG-CHG-CONV-007.md)。形态以原型 `docs/design/task-prototype-v3-20261123.html` 九屏为准；任务执行器与生命周期归 P2-TASK，交付物存储与下载实现归 P4-FILE |
| `PRD-CONV-011` | 会话负责人根据进展自动创建或复用子会话跟进 | [CHG-CONV-009](../../specs/changes/CHG-CONV-009/proposal.md) | [TC-P1-CONV-063 至 068](../../specs/test/P1-CONV/test-plan.md#followup-conv-011) | `partial` | 冻结候选 `1a8c67c2` 的 macOS 浏览器 312/312，Windows 311/312；唯一 Windows 失败为 P1 依赖任务完成后 500ms 启动 SLO，等待修复候选复验。产品实现可运行，追溯保持 `partial`；按 [P1 test-plan](../../specs/test/P1-CONV/test-plan.md#followup-conv-011) 与验收索引记录。 |

### P2 · 任务与执行
<a id="p2"></a>

| PRD | 名称 | CHANGE | TEST | 覆盖 | 缺口 |
|---|---|---|---|---|---|
| `PRD-TASK-001` | 任务生命周期与执行组 | [CHG-LEGACY-P2-TASK](../../specs/changes/CHG-LEGACY-P2-TASK/spec.md) | [TC-P2-001](../../specs/test/P2-TASK/test-plan.md#tc-p2-001) | `partial` |  有已执行的 6 条 AC 与 96 条断言；缺正式 TASK change 包及完整开发 spec，因此为 `partial`。 |
| `PRD-TASK-002` | 任务概览与进度 | [CHG-LEGACY-P2-TASK](../../specs/changes/CHG-LEGACY-P2-TASK/spec.md) | [TC-P2-002](../../specs/test/P2-TASK/test-plan.md#tc-p2-002) | `partial` |  有已执行的 4 条 AC 与 61 条断言；进度刷新行为可复验，但完整产物链未齐，因此为 `partial`。 |
| `PRD-TASK-003` | 长任务异步与开始/结束消息 | [CHG-LEGACY-P2-TASK](../../specs/changes/CHG-LEGACY-P2-TASK/spec.md) | [TC-P2-003](../../specs/test/P2-TASK/test-plan.md#tc-p2-003) | `partial` |  有已执行的 6 条 AC 与 114 条断言；长任务通知有实现与测试，完整产物链未齐，因此为 `partial`。 |
| `PRD-TASK-006` | 取消·重试·预算·恢复 | [CHG-LEGACY-P2-TASK](../../specs/changes/CHG-LEGACY-P2-TASK/spec.md) | [TC-P2-004](../../specs/test/P2-TASK/test-plan.md#tc-p2-004) | `partial` |  有部分已执行的 AC 与 88 条断言；runtime 预算仍有缺口，覆盖为 `partial`。 |
| `PRD-TASK-004` | 复杂度分级与确认门禁 | [CHG-LEGACY-P2-TASK](../../specs/changes/CHG-LEGACY-P2-TASK/spec.md) | [TC-P2-005](../../specs/test/P2-TASK/test-plan.md#tc-p2-005) | `partial` |  有部分已执行的 AC 脚本与 102 条断言；C3/C4 经 `/api/chat` 的对话分级证据缺失，因此为 `partial`。 |
| `PRD-TASK-005` | 子会话与任务归属 | [CHG-LEGACY-P2-TASK](../../specs/changes/CHG-LEGACY-P2-TASK/spec.md) | [TC-P2-006](../../specs/test/P2-TASK/test-plan.md#tc-p2-006) | `partial` |  有已执行的 4 条 AC 与 81 条断言；子会话归属可复验，完整产物链未齐，因此为 `partial`。 |
### P3 · 工作台与视图
<a id="p3"></a>

| PRD | 名称 | CHANGE | TEST | 覆盖 | 缺口 |
|---|---|---|---|---|---|
| `PRD-WORK-001` | 双页导航与工作台入口 | [FE-001](../../specs/FE-001-frontend-rebuild/spec.md) / [FE-005](../../specs/FE-005-workbench/spec.md) / [CHG-LEGACY-P3-WORK](../../specs/changes/CHG-LEGACY-P3-WORK/spec.md) | [TC-P3-001](../../specs/test/P3-WORK/test-plan.md#tc-p3-001) | `partial` | FE-001 总签字仍待补测，导航仅两页。 |
| `PRD-WORK-002` | 用量与统计卡 | [FE-005](../../specs/FE-005-workbench/spec.md) / [CHG-LEGACY-P3-WORK](../../specs/changes/CHG-LEGACY-P3-WORK/spec.md) | [TC-P3-002](../../specs/test/P3-WORK/test-plan.md#tc-p3-002) | `partial` | 统计口径/空值/错误态未统一为 PRD AC。 |
| `PRD-WORK-003` | 每日趋势与最近活动 | [FE-005](../../specs/FE-005-workbench/spec.md) / [CHG-LEGACY-P3-WORK](../../specs/changes/CHG-LEGACY-P3-WORK/spec.md) | [TC-P3-003](../../specs/test/P3-WORK/test-plan.md#tc-p3-003) | `partial` | 趋势口径与时区未写产品级定义。 |
| `PRD-WORK-004` | 工作台交付物与三态 | [FE-004](../../specs/FE-004-first-run-empty/spec.md) / [FE-005](../../specs/FE-005-workbench/spec.md) / [CHG-LEGACY-P3-WORK](../../specs/changes/CHG-LEGACY-P3-WORK/spec.md) | [TC-P3-004](../../specs/test/P3-WORK/test-plan.md#tc-p3-004) | `partial` | 空/错误态通过；loading 未捕获，打开/预览未验证；产品 spec 待建。 |
| `PRD-WORK-005` | 自定义视图 13 类块 | [CHG-LEGACY-P3-WORK](../../specs/changes/CHG-LEGACY-P3-WORK/spec.md) | [TC-P3-005](../../specs/test/P3-WORK/test-plan.md#tc-p3-005) | `partial` |  v11 双平台真实浏览器已验证主路径；空/加载/错误/权限边界仅部分完整，按 `partial` 登记。 |
### P4 · 文件与交付物
<a id="p4"></a>

| PRD | 名称 | CHANGE | TEST | 覆盖 | 缺口 |
|---|---|---|---|---|---|
| `PRD-FILE-001` | 会话文件聚合与列表 | [CHG-LEGACY-P4-FILE](../../specs/changes/CHG-LEGACY-P4-FILE/spec.md) | [TC-P4-001](../../specs/test/P4-FILE/test-plan.md#tc-p4-001) | `covered` |  CHG-LEGACY-P4-FILE 七件套、域测试与 v11 双平台 `AC-FILE-001-01..06` 6/6 full 均可定位；完整追溯链已齐。 |
| `PRD-FILE-005` | 工作区目录与输出隔离 | [CHG-LEGACY-P4-FILE](../../specs/changes/CHG-LEGACY-P4-FILE/spec.md) | [TC-P4-002](../../specs/test/P4-FILE/test-plan.md#tc-p4-002) | `covered` |  CHG-LEGACY-P4-FILE 七件套、域测试与 v11 双平台 `AC-FILE-005-01..05` 5/5 full 均可定位；路径隔离/跨根拒绝有原生与浏览器证据。 |
| `PRD-FILE-002` | 上传与附件 | [CHG-LEGACY-P4-FILE](../../specs/changes/CHG-LEGACY-P4-FILE/spec.md) | [TC-P4-003](../../specs/test/P4-FILE/test-plan.md#tc-p4-003) | `covered` |  CHG-LEGACY-P4-FILE 七件套、域测试与 v11 双平台 `AC-FILE-002-01..05` 5/5 full 均可定位；上传、拒绝与批次原子性均有证据。 |
| `PRD-FILE-003` | 交付物卡片与列表 | [FE-003](../../specs/FE-003-chat-capabilities/spec.md) / [FE-005](../../specs/FE-005-workbench/spec.md) / [CHG-LEGACY-P4-FILE](../../specs/changes/CHG-LEGACY-P4-FILE/spec.md) | [TC-P4-004](../../specs/test/P4-FILE/test-plan.md#tc-p4-004) | `covered` |  CHG-LEGACY-P4-FILE 七件套、域测试与 v11 双平台 `AC-FILE-003-01..05` 5/5 full 均可定位；交付物列表/分页有执行证据。 |
| `PRD-FILE-004` | 预览与下载 | [FE-005](../../specs/FE-005-workbench/spec.md) / [CHG-LEGACY-P4-FILE](../../specs/changes/CHG-LEGACY-P4-FILE/spec.md) | [TC-P4-005](../../specs/test/P4-FILE/test-plan.md#tc-p4-005) | `covered` |  CHG-LEGACY-P4-FILE 七件套、域测试与 v11 双平台 `AC-FILE-004-01..06` 6/6 full 均可定位；类型预览、下载、恢复与边界有证据。 |
| `PRD-FILE-006` | 文件生成（PDF/Office/图片） | [CHG-LEGACY-P4-FILE](../../specs/changes/CHG-LEGACY-P4-FILE/spec.md) | [TC-P4-006](../../specs/test/P4-FILE/test-plan.md#tc-p4-006) | `partial` | CHG-LEGACY-P4-FILE 七件套、域测试与 v11 双平台执行记录可定位；`AC-FILE-006-01/03/04` full，`AC-FILE-006-02` partial。 |
### P5 · 记忆
<a id="p5"></a>

| PRD | 名称 | CHANGE | TEST | 覆盖 | 缺口 |
|---|---|---|---|---|---|
| `PRD-MEM-001` | 记忆条目·作用域·搜索 | [CHG-LEGACY-P5-MEM](../../specs/changes/CHG-LEGACY-P5-MEM/spec.md) | [TC-P5-001](../../specs/test/P5-MEM/test-plan.md#tc-p5-001) | `partial` | 后端 6 项记忆测试 pass（可见性/FTS/注入/重启/中文搜索/隔离）；无 HTTP 层、无前端记忆页、无召回质量/性能矩阵。 |
| `PRD-MEM-006` | 记忆迁移与索引 | [CHG-LEGACY-P5-MEM](../../specs/changes/CHG-LEGACY-P5-MEM/spec.md) | [TC-P5-002](../../specs/test/P5-MEM/test-plan.md#tc-p5-002) | `partial` |  v11 macOS 与 Windows 对两条 AC 完整通过；历史域测试仍缺迁移与回滚的全域产物链，覆盖轴保持 `partial`。 |
| `PRD-MEM-002` | 实体·关系·金字塔 | [CHG-LEGACY-P5-MEM](../../specs/changes/CHG-LEGACY-P5-MEM/spec.md) | [TC-P5-003](../../specs/test/P5-MEM/test-plan.md#tc-p5-003) | `partial` | V3 pipeline 测试 pass；实体/图谱/金字塔 HTTP 与失败路径未测。 |
| `PRD-MEM-003` | 冲突与争议保留 | [CHG-LEGACY-P5-MEM](../../specs/changes/CHG-LEGACY-P5-MEM/spec.md) | [TC-P5-004](../../specs/test/P5-MEM/test-plan.md#tc-p5-004) | `partial` | 冲突/偏好/canonical 测试 pass；冲突产品规则/UI 未测。 |
| `PRD-MEM-004` | 召回 R1/R2 | [CHG-LEGACY-P5-MEM](../../specs/changes/CHG-LEGACY-P5-MEM/spec.md) | [TC-P5-005](../../specs/test/P5-MEM/test-plan.md#tc-p5-005) | `partial` | R1/R2 测试 pass；真实质量/延迟/降级矩阵未测。 |
| `PRD-MEM-005` | 向量召回与巩固 | [CHG-LEGACY-P5-MEM](../../specs/changes/CHG-LEGACY-P5-MEM/spec.md) | [TC-P5-006](../../specs/test/P5-MEM/test-plan.md#tc-p5-006) | `partial` | 巩固/向量 6 测试 pass；无 UI/端到端。 |
### P6 · 团队与智能体
<a id="p6"></a>

| PRD | 名称 | CHANGE | TEST | 覆盖 | 缺口 |
|---|---|---|---|---|---|
| `PRD-TEAM-001` | 智能体 roster 与模型 | [CHG-LEGACY-P6-TEAM](../../specs/changes/CHG-LEGACY-P6-TEAM/spec.md) | [TC-P6-001](../../specs/test/P6-TEAM/test-plan.md#tc-p6-001) | `covered` | 前端空态/失败恢复、真实 roster/model 读取及 Chrome `AC-TEAM-001-01/02` 通过；跨域验收索引见[十域验收记录](../../specs/test/ten-domain-acceptance.md)。 |
| `PRD-TEAM-002` | 团队成员=子会话+负责人 | [CHG-LEGACY-P6-TEAM](../../specs/changes/CHG-LEGACY-P6-TEAM/spec.md) | [TC-P6-002](../../specs/test/P6-TEAM/test-plan.md#tc-p6-002) | `covered` | 两条独立非主会话创建路径、角色 agent 持久化、子会话隔离与 Chrome `AC-TEAM-002-01/02` 通过。 |
| `PRD-TEAM-005` | 团队内部消息隔离 | [CHG-LEGACY-P6-TEAM](../../specs/changes/CHG-LEGACY-P6-TEAM/spec.md) | [TC-P6-003](../../specs/test/P6-TEAM/test-plan.md#tc-p6-003) | `covered` | 成员可读、非成员读写拒绝、刷新后持久唯一及 Chrome `AC-TEAM-005-01/02` 通过。 |
| `PRD-TEAM-003` | 团队模板·角色·触发器 | [CHG-LEGACY-P6-TEAM](../../specs/changes/CHG-LEGACY-P6-TEAM/spec.md) | [TC-P6-004](../../specs/test/P6-TEAM/test-plan.md#tc-p6-004) | `covered` | 角色模板保存/应用、触发器真实投递和错误重试及 Chrome `AC-TEAM-003-01/02` 通过。 |
| `PRD-TEAM-004` | 团队只读投影与对话创建 | [CHG-LEGACY-P6-TEAM](../../specs/changes/CHG-LEGACY-P6-TEAM/spec.md) | [TC-P6-005](../../specs/test/P6-TEAM/test-plan.md#tc-p6-005) | `covered` | 精确新会话对话创建、持久投影、离线恢复/375px/键盘及 Chrome `AC-TEAM-004-01/02` 通过。 |
| `PRD-TEAM-006` | 子代理并行与团队任务板 | [CHG-LEGACY-P6-TEAM](../../specs/changes/CHG-LEGACY-P6-TEAM/spec.md) | [TC-P6-006](../../specs/test/P6-TEAM/test-plan.md#tc-p6-006) | `covered` | 不同成员的真实并行任务、进度/终态、取消权限拒绝与恢复及 Chrome `AC-TEAM-006-01/02` 通过。 |
### P7 · 调度
<a id="p7"></a>

| PRD | 名称 | CHANGE | TEST | 覆盖 | 缺口 |
|---|---|---|---|---|---|
| `PRD-SCHED-001` | 定时任务 CRUD | [CHG-LEGACY-P7-SCHED](../../specs/changes/CHG-LEGACY-P7-SCHED/spec.md) | [TC-P7-001](../../specs/test/P7-SCHED/test-plan.md#tc-p7-001) | `covered` | 六类产物逐 PRD 映射于 change 包；冻结候选 `1a8c67c2` 同 SHA 双平台 Chrome AC full。正式记录见[验收索引](../../specs/test/ten-domain-acceptance.md)。 |
| `PRD-SCHED-002` | 列表与下次运行时间 | [CHG-LEGACY-P7-SCHED](../../specs/changes/CHG-LEGACY-P7-SCHED/spec.md) | [TC-P7-002](../../specs/test/P7-SCHED/test-plan.md#tc-p7-002) | `covered` | 六类产物逐 PRD 映射于 change 包；冻结候选 `1a8c67c2` 同 SHA 双平台 Chrome AC full。正式记录见[验收索引](../../specs/test/ten-domain-acceptance.md)。 |
| `PRD-SCHED-003` | 立即运行与幂等 | [CHG-LEGACY-P7-SCHED](../../specs/changes/CHG-LEGACY-P7-SCHED/spec.md) | [TC-P7-003](../../specs/test/P7-SCHED/test-plan.md#tc-p7-003) | `covered` | 六类产物逐 PRD 映射于 change 包；冻结候选 `1a8c67c2` 同 SHA 双平台 Chrome AC full，含重复触发幂等。结果见[验收索引](../../specs/test/ten-domain-acceptance.md)。 |
| `PRD-SCHED-004` | 重复规则与时区 | [CHG-LEGACY-P7-SCHED](../../specs/changes/CHG-LEGACY-P7-SCHED/spec.md) | [TC-P7-004](../../specs/test/P7-SCHED/test-plan.md#tc-p7-004) | `covered` | 六类产物逐 PRD 映射于 change 包；冻结候选 `1a8c67c2` 同 SHA 双平台 Chrome AC full；DST 专项仍为扩展边界。结果见[验收索引](../../specs/test/ten-domain-acceptance.md)。 |
| `PRD-SCHED-005` | 失败·重试·通知 | [CHG-LEGACY-P7-SCHED](../../specs/changes/CHG-LEGACY-P7-SCHED/spec.md) | [TC-P7-005](../../specs/test/P7-SCHED/test-plan.md#tc-p7-005) | `covered` | 六类产物逐 PRD 映射于 change 包；冻结候选 `1a8c67c2` 同 SHA 双平台 Chrome AC full，含失败通知、重试和重启回读。结果见[验收索引](../../specs/test/ten-domain-acceptance.md)。 |
### P8 · 设置与系统
<a id="p8"></a>

| PRD | 名称 | CHANGE | TEST | 覆盖 | 缺口 |
|---|---|---|---|---|---|
| `PRD-SET-001` | 模型与 Provider | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [TC-P8-001](../../specs/test/P8-SET/test-plan.md#tc-p8-001) | `covered` | 六类产物已逐项映射；设置页、模型选择、配置刷新与同 SHA 双平台 P8 Chrome 证据 24/24 full。Windows 原生安装/升级/回退同 SHA 通过，结果见[验收索引](../../specs/test/ten-domain-acceptance.md)。 |
| `PRD-SET-002` | 权限·沙盒·审批 | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [TC-P8-002](../../specs/test/P8-SET/test-plan.md#tc-p8-002) | `covered` | 六类产物链齐；服务端拒绝、审批与 UI fail-closed 通过，同 SHA P8 Chrome 24/24 full。 |
| `PRD-SET-003` | 外观·主题·语言 | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [TC-P8-003](../../specs/test/P8-SET/test-plan.md#tc-p8-003) | `covered` | 六类产物链齐；主题/语言及刷新恢复有同 SHA P8 Chrome 24/24 full 证据。 |
| `PRD-SET-005` | 快捷键·关于·版本 | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [TC-P8-004](../../specs/test/P8-SET/test-plan.md#tc-p8-004) | `covered` | 六类产物链齐；快捷键/关于状态通过同 SHA P8 Chrome 24/24 full。 |
| `PRD-SET-004` | 数据目录·备份·恢复 | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [TC-P8-005](../../specs/test/P8-SET/test-plan.md#tc-p8-005) | `covered` | 六类产物链齐；备份、恢复、回滚、迁移有同 SHA 浏览器及 Windows 原生验收证据。 |
| `PRD-SET-006` | 能力管理（MCP/CLI/Skills/目录） | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [TC-P8-006](../../specs/test/P8-SET/test-plan.md#tc-p8-006) | `covered` | 六类产物链齐；能力管理入口与失败恢复纳入同 SHA P8 Chrome full 矩阵。 |
| `PRD-SYS-001` | 本地单用户与鉴权边界 | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [TC-P8-007](../../specs/test/P8-SET/test-plan.md#tc-p8-007) | `covered` | 六类产物链齐；本地访问及 Host/Origin 拒绝通过同 SHA P8 Chrome 矩阵。 |
| `PRD-SYS-002` | 权限 fail-closed | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [TC-P8-008](../../specs/test/P8-SET/test-plan.md#tc-p8-008) | `covered` | 六类产物链齐；拒绝和无待审批状态通过同 SHA P8 Chrome 24/24 full。 |
| `PRD-SYS-004` | 数据备份·迁移·回滚 | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [TC-P8-009](../../specs/test/P8-SET/test-plan.md#tc-p8-009) | `covered` | 六类产物链齐；真实 SQLite/工作区回读、回滚和迁移有同 SHA 浏览器/原生证据。 |
| `PRD-SYS-003` | 健康检查与运行时状态 | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [TC-P8-010](../../specs/test/P8-SET/test-plan.md#tc-p8-010) | `covered` | 六类产物链齐；加载、空、失败、403 与重试通过同 SHA P8 Chrome 24/24 full。 |
| `PRD-SYS-005` | 日志与审计 | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [TC-P8-011](../../specs/test/P8-SET/test-plan.md#tc-p8-011) | `covered` | 六类产物链齐；持久审计回读与拒绝/重试通过同 SHA P8 Chrome 矩阵。 |
| `PRD-SYS-006` | 安装·升级·便携包 | [CHG-LEGACY-P8-SET](../../specs/changes/CHG-LEGACY-P8-SET/spec.md) | [TC-P8-012](../../specs/test/P8-SET/test-plan.md#tc-p8-012) | `covered` | 六类产物链齐；same-SHA P8 浏览器通过，Windows 安装、升级、回退原生进程同 SHA 全通过。 |
### P9 · 工具与能力
<a id="p9"></a>

| PRD | 名称 | CHANGE | TEST | 覆盖 | 缺口 |
|---|---|---|---|---|---|
| `PRD-TOOL-001` | 工具注册·执行·审计 | [CHG-LEGACY-P9-TOOL](../../specs/changes/CHG-LEGACY-P9-TOOL/spec.md) | [TC-P9-001](../../specs/test/P9-TOOL/test-plan.md#tc-p9-001) | `covered` | 六类产物链齐；工具执行、审批回执、审计关联与失败重试由同 SHA P9 Chrome full 验证。 |
| `PRD-TOOL-002` | 权限·审批·沙盒 | [CHG-LEGACY-P9-TOOL](../../specs/changes/CHG-LEGACY-P9-TOOL/spec.md) | [TC-P9-002](../../specs/test/P9-TOOL/test-plan.md#tc-p9-002) | `covered` | 六类产物链齐；同 SHA P9 Chrome 验证审批通过、拒绝及沙盒边界，14/14 full。 |
| `PRD-TOOL-003` | Skills 发现与加载 | [CHG-LEGACY-P9-TOOL](../../specs/changes/CHG-LEGACY-P9-TOOL/spec.md) | [TC-P9-003](../../specs/test/P9-TOOL/test-plan.md#tc-p9-003) | `covered` | 六类产物链齐；Skills 扫描、启停、详情和 unavailable 状态纳入同 SHA P9 Chrome full。 |
| `PRD-TOOL-005` | CLI 工具白名单 | [CHG-LEGACY-P9-TOOL](../../specs/changes/CHG-LEGACY-P9-TOOL/spec.md) | [TC-P9-004](../../specs/test/P9-TOOL/test-plan.md#tc-p9-004) | `covered` | 六类产物链齐；无害命令执行、审批拒绝、退出码和环境隔离通过同 SHA P9 Chrome。 |
| `PRD-TOOL-004` | MCP 接入 | [CHG-LEGACY-P9-TOOL](../../specs/changes/CHG-LEGACY-P9-TOOL/spec.md) | [TC-P9-005](../../specs/test/P9-TOOL/test-plan.md#tc-p9-005) | `covered` | 六类产物链齐；MCP 连接、启停、调用与错误恢复由同 SHA P9 Chrome full 验证。 |
| `PRD-TOOL-006` | 联网搜索与抓取 | [CHG-LEGACY-P9-TOOL](../../specs/changes/CHG-LEGACY-P9-TOOL/spec.md) | [TC-P9-006](../../specs/test/P9-TOOL/test-plan.md#tc-p9-006) | `covered` | 六类产物链齐；审批后的搜索/抓取与拒绝策略通过同 SHA P9 Chrome full。 |
| `PRD-TOOL-007` | 能力目录 L0–L3 | [CHG-LEGACY-P9-TOOL](../../specs/changes/CHG-LEGACY-P9-TOOL/spec.md) | [TC-P9-007](../../specs/test/P9-TOOL/test-plan.md#tc-p9-007) | `covered` | 六类产物链齐；目录节点、分页、详情、空态和失败加载通过同 SHA P9 Chrome full。 |
### P10 · 指标
<a id="p10"></a>

| PRD | 名称 | CHANGE | TEST | 覆盖 | 缺口 |
|---|---|---|---|---|---|
| `PRD-METRIC-001` | 系统性能指标 | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) / [CHG-LEGACY-P10-METRIC](../../specs/changes/CHG-LEGACY-P10-METRIC/spec.md) | [TC-P10-001](../../specs/test/P10-METRIC/test-plan.md#tc-p10-001) | `covered` | FE-008 与当前六类产物映射已齐；冻结候选 `1a8c67c2` 双平台 Chrome AC full，真样本和错误恢复见[验收索引](../../specs/test/ten-domain-acceptance.md)。 |
| `PRD-METRIC-002` | 任务质量指标 | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) / [CHG-LEGACY-P10-METRIC](../../specs/changes/CHG-LEGACY-P10-METRIC/spec.md) | [TC-P10-002](../../specs/test/P10-METRIC/test-plan.md#tc-p10-002) | `covered` | FE-008 与当前六类产物映射已齐；冻结候选 `1a8c67c2` 双平台 Chrome AC full，含真实任务分子/分母核对。 |
| `PRD-METRIC-003` | 延迟 p50/p90 | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) / [CHG-LEGACY-P10-METRIC](../../specs/changes/CHG-LEGACY-P10-METRIC/spec.md) | [TC-P10-003](../../specs/test/P10-METRIC/test-plan.md#tc-p10-003) | `covered` | FE-008 与当前六类产物映射已齐；冻结候选 `1a8c67c2` 双平台 Chrome AC full，含真实延迟样本与错误恢复。 |
| `PRD-METRIC-004` | 7/30 天窗口与 partial | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) / [CHG-LEGACY-P10-METRIC](../../specs/changes/CHG-LEGACY-P10-METRIC/spec.md) | [TC-P10-004](../../specs/test/P10-METRIC/test-plan.md#tc-p10-004) | `covered` | FE-008 与当前六类产物映射已齐；冻结候选 `1a8c67c2` 双平台 Chrome AC full，含 7/30 天、键盘/窄屏。 |
| `PRD-METRIC-005` | 明细表与口径说明 | [FE-008](../../specs/FE-008-metrics-dashboard/spec.md) / [CHG-LEGACY-P10-METRIC](../../specs/changes/CHG-LEGACY-P10-METRIC/spec.md) | [TC-P10-005](../../specs/test/P10-METRIC/test-plan.md#tc-p10-005) | `covered` | FE-008 与当前六类产物映射已齐；冻结候选 `1a8c67c2` 双平台 Chrome AC full，含错误隐藏旧数据与重试恢复。 |
| `PRD-METRIC-006` | 导出·对比·告警 | [CHG-LEGACY-P10-METRIC](../../specs/changes/CHG-LEGACY-P10-METRIC/spec.md#p10-current-prd-ac) | [TC-P10-006](../../specs/test/P10-METRIC/test-plan.md#tc-p10-006) | `covered` | 六类产物逐项映射；冻结候选 `1a8c67c2` 双平台 Chrome AC full，CSV/告警阈值持久化可回读。 |

## 4. 历史 FE/COMP 变更映射

| 历史目录 | 新 ID | 主要覆盖 PRD | 说明 |
|---|---|---|---|
| `FE-001-frontend-rebuild` | `CHG-LEGACY-001` | CONV-001/002/004, WORK-001 | 不重命名，保留原目录与证据 |
| `FE-002-chat-robustness` | `CHG-LEGACY-002` | CONV-005, SYNC-001 | 同上 |
| `FE-003-chat-capabilities` | `CHG-LEGACY-003` | CONV-001/003/004, FILE-003 | 同上 |
| `FE-004-first-run-empty` | `CHG-LEGACY-004` | CONV-002, WORK-004 | 同上 |
| `FE-005-workbench` | `CHG-LEGACY-005` | WORK-001/002/003/004, FILE-004 | 同上 |
| `FE-006-chat-experience` | `CHG-LEGACY-006` | CONV-006, SYNC-003 | 同上 |
| `FE-007-ancestor-messages` | `CHG-LEGACY-007` | CONV-007 | 同上 |
| `FE-008-metrics-dashboard` | `CHG-LEGACY-008` | METRIC-001/002/003/004/005 | 同上 |
| `FE-009-web-multitab` | `CHG-LEGACY-009` | SYNC-002 | 同上 |
| `FE-009-frontend-tests` | `CHG-LEGACY-010` | 跨域测试基础设施 | 编号冲突，保留全名 |
| `COMP-conversation-panel` | `COMP-LEGACY-001` | CONV-004 | 组件契约，不单独算 change |
| `COMP-timeline-groups` | `COMP-LEGACY-002` | CONV-007 | 同上 |
| `COMP-timeline-tip` | `COMP-LEGACY-003` | CONV-007 | 同上 |
| `COMP-message-colors` | `COMP-LEGACY-004` | CONV-004 | 同上 |
| `COMP-composer-send-mode` | `COMP-LEGACY-005` | CONV-006 | 同上 |

## 5. 2026-12-04 历史缺口

- **P1 会话与消息**：`PRD-CONV-011` 为 partial；冻结候选 `1a8c67c2` 仅 Windows 依赖启动 500ms SLO 失败，其他 P1 浏览器 checks 通过，等待修复候选复验。原 13 个 PRD 为 covered；`PRD-CONV-009`（会话内任务与编排）于 2026-11-26 交付并签发，26 条 AC 全 pass、560 条断言。非阻塞项：`AC-CONV-008-05` 的组件级负路径（G18）仍缺断言；真实厂商 403、跨标签双 WS、断网 e2e 与物理输入法属环境限制。
- **P2 任务与执行**：`PRD-TASK-001`（implemented）、`PRD-TASK-002`（implemented）、`PRD-TASK-003`（implemented）、`PRD-TASK-005`（implemented）、`PRD-TASK-004`（partial，C3/C4 对话分级证据缺失）、`PRD-TASK-006`（partial，`/runtime` 预算未接线）
- **P3 工作台与视图**：5 个 PRD 均有可执行线索，追溯状态保持 partial；WORK-005 的空/加载/错误/权限 AC 仍未完整。
- **P4 文件与交付物**：`PRD-FILE-001/002/003/004/005` covered；`PRD-FILE-006` partial（AC-FILE-006-02 partial）。
- **P5 记忆**：`PRD-MEM-001`（partial）、`PRD-MEM-006`（unimplemented）、`PRD-MEM-002`（partial）、`PRD-MEM-003`（partial）、`PRD-MEM-004`（partial）、`PRD-MEM-005`（partial）
- **P6 团队与智能体**：`PRD-TEAM-001`、`PRD-TEAM-002`、`PRD-TEAM-005`、`PRD-TEAM-003`、`PRD-TEAM-004`、`PRD-TEAM-006` 均为 `covered`（12/12 AC 真实 Chrome full；见 P6 测试计划报告链接）。
- **P7 调度**：`PRD-SCHED-001..005` 均为 `covered`；冻结候选 `1a8c67c2` 双平台 10/10 AC full。
- **P8 设置与系统**：`PRD-SET-001..006`、`PRD-SYS-001..006` 均为 `covered`；冻结候选 P8 24/24 AC full，Windows 安装、升级、回退原生流程通过。
- **P9 工具与能力**：`PRD-TOOL-001..007` 均为 `covered`；冻结候选 P9 14/14 AC full。
- **P10 指标**：`PRD-METRIC-001..006` 均为 `covered`；冻结候选 P10 双平台 12/12 AC full。

## 6. 维护规则

- 每次变更完成：更新对应 PRD 行、CHANGE、TEST、覆盖与证据。
- 状态只按真实证据调整，不得无证据升级；发现不实立即降级并写原因。
- 产品 spec 已建，链接必须是真实锚点；TEST 链接必须指向具体用例锚点。
- 每季度清一次 gap；连续两个季度未补的升级到项目风险清单。
