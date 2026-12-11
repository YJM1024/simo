# F01 会话与消息 · 测试

| 字段 | 取值 |
|---|---|
| 对象 | `F01` |
| 文件类型 | `分类 INDEX` |
| owner 角色 | 测试 |
| 版本 | `v1.0` |
| 最近变更号 | `CHG-MIG-001` |
| 更新时间 | `2026-12-10` |

## 本层范围

本层登记 F01 分类下 13 个功能点的测试概要，编号与 PRD-CONV-001..009、PRD-SYNC-001..004 一一对应。每节只写用例编号范围、覆盖的验收标准、证据通道与当前状态，用例正文与断言细节保留在来源文件 `specs/test/P1-CONV/test-plan.md`。源文件汇总 51 条 AC 全部 `pass`（pass 51 / partial 0 / missing 0 / blocked 0，2026-11-26 验收；源 `:10–11`），矩阵另列 8 条变更级 AC（TC-P1-CONV-055..062）全部 `pass`，单独计数。

## 功能点清单

| 功能点 | 名称 | 对应 PRD | 用例 | 状态 |
|---|---|---|---|---|
| FP-F01-001 | 会话树与主会话 | PRD-CONV-001 | TC-P1-CONV-001..004、035 | pass |
| FP-F01-002 | 会话生命周期 | PRD-CONV-002 | TC-P1-CONV-005..006 | pass |
| FP-F01-003 | 会话搜索与未读 | PRD-CONV-003 | TC-P1-CONV-008..010 | pass |
| FP-F01-004 | 消息流与渲染 | PRD-CONV-004 | TC-P1-CONV-011..013 | pass |
| FP-F01-005 | 发送·流式·断线重连 | PRD-CONV-005 | TC-P1-CONV-016..017 | pass |
| FP-F01-006 | Composer 输入与快捷键 | PRD-CONV-006 | TC-P1-CONV-018..019 | pass |
| FP-F01-007 | 祖先消息整级加载 | PRD-CONV-007 | TC-P1-CONV-014..015 | pass |
| FP-F01-008 | 右栏会话投影 | PRD-CONV-008 | TC-P1-CONV-031..034、036 | pass |
| FP-F01-009 | 会话内任务与编排 | PRD-CONV-009 | TC-P1-CONV-037..054 | pass |
| FP-F01-010 | WS 连接与重连 | PRD-SYNC-001 | TC-P1-CONV-020..021 | pass |
| FP-F01-011 | 多标签状态同步 | PRD-SYNC-002 | TC-P1-CONV-022..023 | pass |
| FP-F01-012 | 发送模式跨标签同步 | PRD-SYNC-003 | TC-P1-CONV-024..025 | pass |
| FP-F01-013 | 未读与已读游标 | PRD-SYNC-004 | TC-P1-CONV-026..028 | pass（与后端待定并列） |

### FP-F01-001 会话树与主会话

- 用例与覆盖：TC-P1-CONV-001..004、035；覆盖 AC-CONV-001-01..05。
- 证据通道：前端组件/集成、后端 HTTP、CDP 端到端（E-FE / E-BE / E-CDP），置顶流程另有 8787 真机走查与截图。
- 状态：pass；CONV 域整体 pass 51/51（源 `:10–11`）。
- 来源：`specs/test/P1-CONV/test-plan.md:223–324`。

### FP-F01-002 会话生命周期

- 用例与覆盖：TC-P1-CONV-005..006；覆盖 AC-CONV-002-01..02（002-03 已移出验收面）。
- 证据通道：前端组件、后端 HTTP、CDP 端到端（E-FE / E-BE / E-CDP）。
- 状态：pass；CONV 域整体 pass 51/51（源 `:10–11`）。
- 来源：`specs/test/P1-CONV/test-plan.md:325–368`。

### FP-F01-003 会话搜索与未读

- 用例与覆盖：TC-P1-CONV-008..010；覆盖 AC-CONV-003-01..03。
- 证据通道：前端组件、后端 HTTP、CDP 端到端（E-FE / E-BE / E-CDP）。
- 状态：pass；CONV 域整体 pass 51/51（源 `:10–11`）。
- 来源：`specs/test/P1-CONV/test-plan.md:369–422`。

### FP-F01-004 消息流与渲染

- 用例与覆盖：TC-P1-CONV-011..013；覆盖 AC-CONV-004-01..03。
- 证据通道：前端组件、后端 HTTP（E-FE / E-BE）。
- 状态：pass；CONV 域整体 pass 51/51（源 `:10–11`）。
- 来源：`specs/test/P1-CONV/test-plan.md:423–463`。

### FP-F01-005 发送·流式·断线重连

- 用例与覆盖：TC-P1-CONV-016..017；覆盖 AC-CONV-005-01..02。
- 证据通道：前端组件、后端 HTTP/WS（含假上游）、CDP 历史（E-FE / E-BE / E-CDP）；真实厂商 403 与跨标签双 WS 只记环境限制，不进判据。
- 状态：pass；CONV 域整体 pass 51/51（源 `:10–11`）。
- 来源：`specs/test/P1-CONV/test-plan.md:494–520`。

### FP-F01-006 Composer 输入与快捷键

- 用例与覆盖：TC-P1-CONV-018..019；覆盖 AC-CONV-006-01..02。
- 证据通道：前端组件单测（E-FE）；IME 由 CDP `Input.imeSetComposition` 五点取证，物理输入法未覆盖。
- 状态：pass；CONV 域整体 pass 51/51（源 `:10–11`）。
- 来源：`specs/test/P1-CONV/test-plan.md:521–544`。

### FP-F01-007 祖先消息整级加载

- 用例与覆盖：TC-P1-CONV-014..015；覆盖 AC-CONV-007-01..02。
- 证据通道：前端组件/集成、后端 HTTP、真机 CDP 验收（E-FE / E-BE / E-ACC6）。
- 状态：pass；CONV 域整体 pass 51/51（源 `:10–11`）。
- 来源：`specs/test/P1-CONV/test-plan.md:464–493`。

### FP-F01-008 右栏会话投影

- 用例与覆盖：TC-P1-CONV-031..034、036；覆盖 AC-CONV-008-01..05。
- 证据通道：前端组件/集成、后端 HTTP（含 ETag）、真机 CDP 与独立验收（E-FE / E-BE / E-ACC5 / E-ACC6）。
- 状态：pass；CONV 域整体 pass 51/51（源 `:10–11`）。
- 来源：`specs/test/P1-CONV/test-plan.md:545–614`。

### FP-F01-009 会话内任务与编排

- 用例与覆盖：TC-P1-CONV-037..054；覆盖 AC-CONV-009-01..18（变更级 TC-P1-CONV-055..062 另计）。
- 证据通道：断言脚本 `scripts/ac/AC-CONV-009-01.mjs` 至 `-18.mjs`，覆盖组件、接口、集成、端到端四类通道，断言合计 367 条。
- 状态：pass（18/18）；CONV 域整体 pass 51/51（源 `:10–11`）。
- 来源：`specs/test/P1-CONV/test-plan.md:911–1230`。

### FP-F01-010 WS 连接与重连

- 用例与覆盖：TC-P1-CONV-020..021；覆盖 AC-SYNC-001-01..02。
- 证据通道：前端集成、后端 HTTP/WS（E-FE / E-BE），另有杀进程断线重连真机实测。
- 状态：pass；CONV 域整体 pass 51/51（源 `:10–11`）。
- 来源：`specs/test/P1-CONV/test-plan.md:615–638`。

### FP-F01-011 多标签状态同步

- 用例与覆盖：TC-P1-CONV-022..023；覆盖 AC-SYNC-002-01..02。
- 证据通道：前端组件（`App.tabsync` 套件，E-FE）；真实双标签时序归手工 M-03。
- 状态：pass；CONV 域整体 pass 51/51（源 `:10–11`）。
- 来源：`specs/test/P1-CONV/test-plan.md:639–664`。

### FP-F01-012 发送模式跨标签同步

- 用例与覆盖：TC-P1-CONV-024..025；覆盖 AC-SYNC-003-01..02。
- 证据通道：前端组件（`Composer.test.tsx` 双实例与降级，E-FE）；真实双标签归手工 M-03。
- 状态：pass；CONV 域整体 pass 51/51（源 `:10–11`）。
- 来源：`specs/test/P1-CONV/test-plan.md:665–689`。

### FP-F01-013 未读与已读游标

- 用例与覆盖：TC-P1-CONV-026..028；覆盖 AC-SYNC-004-01..03。
- 证据通道：前端组件、后端 HTTP、CDP 端到端（E-FE / E-BE / E-CDP）。
- 状态：pass；CONV 域整体 pass 51/51（源 `:10–11`）。
- 冲突与口径：后端树记「待定：材料冲突，无读游标表与接口，AC-SYNC-004-03 记为 `missing`」；本树的 `pass` 是当时材料口径，两方并列，不作为唯一结论。
- 来源：`specs/test/P1-CONV/test-plan.md:690–733`。

## 变更历史

| 变更号 | 日期 | 变更摘要 |
|---|---|---|
| CHG-MIG-001 | 2026-12-10 | 从 `specs/test/P1-CONV/test-plan.md` 迁入 13 个功能点的测试概要。 |
