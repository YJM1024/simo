# 未实现功能点盘点（UNIMPLEMENTED）

> 历史快照（2026-11-27）。以下保留当时的 72 点盘点及原始编号。当前 73 个功能点及验收记录见[正式功能树](TREE.md)与[签收索引](../../specs/test/ten-domain-acceptance.md)。
> 口径：只认产品状态字段。`implemented` / `partial` / `unimplemented` 是实现状态轴，与 `covered` / `partial` / `gap` 的覆盖轴分开计数（定义见 `docs/product/TRACEABILITY.md:11-13`）。
> 复算：`node .tmp/gen-unimpl.mjs` 重新生成本文件第一节；行号指向生成时的文件。

## 1. 未实现与部分实现总表

全仓 72 个 L3 功能点，实现状态为 **已实现 25 / 部分实现 35 / 未实现 12**；另按覆盖轴是 13 covered / 37 partial / 22 gap（`docs/product/TREE.md:82`、`docs/product/TRACEABILITY.md:3`、`docs/product/SPEC-GAP.md:15`）。下表按域列出未实现与部分实现的点，"出处"给功能树行与产品 spec 状态行。

| 域 | 功能点 | 已实现 | 部分实现 | 未实现 |
|---|---:|---:|---:|---:|
| P1 会话与消息 | 13 | 13 | 0 | 0 |
| P2 任务与执行 | 6 | 4 | 2 | 0 |
| P3 工作台与视图 | 5 | 3 | 1 | 1 |
| P4 文件与交付物 | 6 | 1 | 5 | 0 |
| P5 记忆 | 6 | 0 | 5 | 1 |
| P6 团队与智能体 | 6 | 0 | 4 | 2 |
| P7 调度 | 5 | 0 | 4 | 1 |
| P8 设置与系统 | 12 | 1 | 8 | 3 |
| P9 工具与能力 | 7 | 0 | 4 | 3 |
| P10 指标 | 6 | 3 | 2 | 1 |
| **合计** | **72** | **25** | **35** | **12** |

### P2 · 任务与执行（未实现 0，部分 2）

| 编号 | 名称 | 当前状态 | 出处 |
|---|---|---|---|
| `PRD-TASK-006` | 取消·重试·预算·恢复 | `partial` | `docs/product/TREE.md:167`；`specs/product/P2-TASK/spec.md:111` |
| `PRD-TASK-004` | 复杂度分级与确认门禁 | `partial` | `docs/product/TREE.md:173`；`specs/product/P2-TASK/spec.md:136` |

### P3 · 工作台与视图（未实现 1，部分 1）

| 编号 | 名称 | 当前状态 | 出处 |
|---|---|---|---|
| `PRD-WORK-004` | 工作台交付物与三态 | `partial` | `docs/product/TREE.md:198`；`specs/product/P3-WORK/spec.md:80` |
| `PRD-WORK-005` | 自定义视图 13 类块 | `unimplemented` | `docs/product/TREE.md:204`；`specs/product/P3-WORK/spec.md:95` |

### P4 · 文件与交付物（未实现 0，部分 5）

| 编号 | 名称 | 当前状态 | 出处 |
|---|---|---|---|
| `PRD-FILE-001` | 会话文件聚合与列表 | `partial` | `docs/product/TREE.md:215`；`specs/product/P4-FILE/spec.md:41` |
| `PRD-FILE-005` | 工作区目录与输出隔离 | `partial` | `docs/product/TREE.md:216`；`specs/product/P4-FILE/spec.md:61` |
| `PRD-FILE-002` | 上传与附件 | `partial` | `docs/product/TREE.md:222`；`specs/product/P4-FILE/spec.md:83` |
| `PRD-FILE-004` | 预览与下载 | `partial` | `docs/product/TREE.md:234`；`specs/product/P4-FILE/spec.md:127` |
| `PRD-FILE-006` | 文件生成（PDF/Office/图片） | `partial` | `docs/product/TREE.md:240`；`specs/product/P4-FILE/spec.md:151` |

### P5 · 记忆（未实现 1，部分 5）

| 编号 | 名称 | 当前状态 | 出处 |
|---|---|---|---|
| `PRD-MEM-001` | 记忆条目·作用域·搜索 | `partial` | `docs/product/TREE.md:251`；`specs/product/P5-MEM/spec.md:36` |
| `PRD-MEM-006` | 记忆迁移与索引 | `unimplemented` | `docs/product/TREE.md:252`；`specs/product/P5-MEM/spec.md:49` |
| `PRD-MEM-002` | 实体·关系·金字塔 | `partial` | `docs/product/TREE.md:258`；`specs/product/P5-MEM/spec.md:66` |
| `PRD-MEM-003` | 冲突与争议保留 | `partial` | `docs/product/TREE.md:259`；`specs/product/P5-MEM/spec.md:79` |
| `PRD-MEM-004` | 召回 R1/R2 | `partial` | `docs/product/TREE.md:265`；`specs/product/P5-MEM/spec.md:94` |
| `PRD-MEM-005` | 向量召回与巩固 | `partial` | `docs/product/TREE.md:266`；`specs/product/P5-MEM/spec.md:107` |

### P6 · 团队与智能体（未实现 2，部分 4）

| 编号 | 名称 | 当前状态 | 出处 |
|---|---|---|---|
| `PRD-TEAM-001` | 智能体 roster 与模型 | `partial` | `docs/product/TREE.md:277`；`specs/product/P6-TEAM/spec.md:37` |
| `PRD-TEAM-002` | 团队成员=子会话+负责人 | `partial` | `docs/product/TREE.md:283`；`specs/product/P6-TEAM/spec.md:52` |
| `PRD-TEAM-005` | 团队内部消息隔离 | `partial` | `docs/product/TREE.md:284`；`specs/product/P6-TEAM/spec.md:65` |
| `PRD-TEAM-003` | 团队模板·角色·触发器 | `partial` | `docs/product/TREE.md:290`；`specs/product/P6-TEAM/spec.md:80` |
| `PRD-TEAM-004` | 团队只读投影与对话创建 | `unimplemented` | `docs/product/TREE.md:296`；`specs/product/P6-TEAM/spec.md:95` |
| `PRD-TEAM-006` | 子代理并行与团队任务板 | `unimplemented` | `docs/product/TREE.md:297`；`specs/product/P6-TEAM/spec.md:110` |

### P7 · 调度（未实现 1，部分 4）

| 编号 | 名称 | 当前状态 | 出处 |
|---|---|---|---|
| `PRD-SCHED-001` | 定时任务 CRUD | `partial` | `docs/product/TREE.md:308`；`specs/product/P7-SCHED/spec.md:37` |
| `PRD-SCHED-002` | 列表与下次运行时间 | `partial` | `docs/product/TREE.md:309`；`specs/product/P7-SCHED/spec.md:50` |
| `PRD-SCHED-003` | 立即运行与幂等 | `partial` | `docs/product/TREE.md:315`；`specs/product/P7-SCHED/spec.md:65` |
| `PRD-SCHED-004` | 重复规则与时区 | `partial` | `docs/product/TREE.md:321`；`specs/product/P7-SCHED/spec.md:80` |
| `PRD-SCHED-005` | 失败·重试·通知 | `unimplemented` | `docs/product/TREE.md:327`；`specs/product/P7-SCHED/spec.md:95` |

### P8 · 设置与系统（未实现 3，部分 8）

| 编号 | 名称 | 当前状态 | 出处 |
|---|---|---|---|
| `PRD-SET-001` | 模型与 Provider | `partial` | `docs/product/TREE.md:338`；`specs/product/P8-SET/spec.md:38` |
| `PRD-SET-002` | 权限·沙盒·审批 | `partial` | `docs/product/TREE.md:339`；`specs/product/P8-SET/spec.md:51` |
| `PRD-SET-003` | 外观·主题·语言 | `unimplemented` | `docs/product/TREE.md:345`；`specs/product/P8-SET/spec.md:66` |
| `PRD-SET-005` | 快捷键·关于·版本 | `unimplemented` | `docs/product/TREE.md:346`；`specs/product/P8-SET/spec.md:81` |
| `PRD-SET-004` | 数据目录·备份·恢复 | `partial` | `docs/product/TREE.md:352`；`specs/product/P8-SET/spec.md:98` |
| `PRD-SET-006` | 能力管理（MCP/CLI/Skills/目录） | `unimplemented` | `docs/product/TREE.md:353`；`specs/product/P8-SET/spec.md:111` |
| `PRD-SYS-001` | 本地单用户与鉴权边界 | `partial` | `docs/product/TREE.md:359`；`specs/product/P8-SET/spec.md:128` |
| `PRD-SYS-002` | 权限 fail-closed | `partial` | `docs/product/TREE.md:360`；`specs/product/P8-SET/spec.md:141` |
| `PRD-SYS-004` | 数据备份·迁移·回滚 | `partial` | `docs/product/TREE.md:361`；`specs/product/P8-SET/spec.md:154` |
| `PRD-SYS-005` | 日志与审计 | `partial` | `docs/product/TREE.md:368`；`specs/product/P8-SET/spec.md:182` |
| `PRD-SYS-006` | 安装·升级·便携包 | `partial` | `docs/product/TREE.md:369`；`specs/product/P8-SET/spec.md:195` |

### P9 · 工具与能力（未实现 3，部分 4）

| 编号 | 名称 | 当前状态 | 出处 |
|---|---|---|---|
| `PRD-TOOL-001` | 工具注册·执行·审计 | `partial` | `docs/product/TREE.md:380`；`specs/product/P9-TOOL/spec.md:37` |
| `PRD-TOOL-002` | 权限·审批·沙盒 | `partial` | `docs/product/TREE.md:381`；`specs/product/P9-TOOL/spec.md:50` |
| `PRD-TOOL-003` | Skills 发现与加载 | `unimplemented` | `docs/product/TREE.md:387`；`specs/product/P9-TOOL/spec.md:65` |
| `PRD-TOOL-005` | CLI 工具白名单 | `partial` | `docs/product/TREE.md:388`；`specs/product/P9-TOOL/spec.md:79` |
| `PRD-TOOL-004` | MCP 接入 | `unimplemented` | `docs/product/TREE.md:394`；`specs/product/P9-TOOL/spec.md:94` |
| `PRD-TOOL-006` | 联网搜索与抓取 | `partial` | `docs/product/TREE.md:395`；`specs/product/P9-TOOL/spec.md:109` |
| `PRD-TOOL-007` | 能力目录 L0–L3 | `unimplemented` | `docs/product/TREE.md:401`；`specs/product/P9-TOOL/spec.md:124` |

### P10 · 指标（未实现 1，部分 2）

| 编号 | 名称 | 当前状态 | 出处 |
|---|---|---|---|
| `PRD-METRIC-002` | 任务质量指标 | `partial` | `docs/product/TREE.md:413`；`specs/product/P10-METRIC/spec.md:49` |
| `PRD-METRIC-003` | 延迟 p50/p90 | `partial` | `docs/product/TREE.md:419`；`specs/product/P10-METRIC/spec.md:64` |
| `PRD-METRIC-006` | 导出·对比·告警 | `unimplemented` | `docs/product/TREE.md:427`；`specs/product/P10-METRIC/spec.md:105` |

三组计数：**已实现 25**、**部分实现 35**、**未实现 12**（合计 72）。未实现点最多的域是 P8、P9，各 3 个；其次 P6 有 2 个，P3、P5、P7、P10 各 1 个，P1、P2、P4 为 0。

## 2. 适合当例子的三个未实现点

### 2.1 `PRD-SET-005` 快捷键·关于·版本

它要在设置里提供「关于」与「快捷键」两块：显示版本号、构建号、运行时与数据目录，并列出全部快捷键、当前绑定与冲突或未绑定状态。它适合当例子，因为整条链路只读不写，版本信息已有 `system.version` 动作可取（`backend/internal/core/action/action.go:130`），快捷键表可以由前端按键注册表直接派生，正例是版本与快捷键逐条可读、反例是取不到版本时显示"未知"而不是空白，两端都容易造。要改的层是前端设置弹窗与快捷键表（挂到已有齿轮按钮，`frontend/src/app.tsx:1581`），后端不需要新接口，复用 `/api/actions/system.version` 与 `/api/runtime/status`，数据层零改动。预计 12–16 小时。

### 2.2 `PRD-TOOL-007` 能力目录 L0–L3

它要提供能力目录页：按 L0 分类到 L2 条目列出全部可调用能力，点开显示说明、权限等级与所属模块，未接入的分类明确标"未接入"。它适合当例子，因为目录数据已经存在动作注册表里（`backend/internal/core/action/action.go` 共 98 条 `def(`，带 R0–R4 权限与一句话说明），属于纯读投影，正例是目录条目数与注册表一致、搜索能命中，反例是空分类与权限不足各有可见反馈。要改的层是后端一个只读聚合接口（读注册表做 L0–L2 分组）与前端目录页、详情抽屉，数据层不加表，缓存只放内存。预计 24–32 小时。

### 2.3 `PRD-TEAM-004` 团队只读投影与对话创建

它要在会话右栏给出团队只读投影：显示团队成员、成员会话入口、团队消息数与交付物清单，团队为空时给空态与创建入口。它适合当例子，因为后端六条只读路由已经存在（`backend/internal/modules/chat/team.go:18-23`），缺的只是前端投影与空态、越权两类负例，不改表结构，也不依赖外部服务。要改的层是前端右栏团队卡与成员跳转，后端仅在需要聚合计数时给 `GET /api/teams/{id}` 补字段，数据层沿用现有 `teams` 与 `sessions` 表。预计 20–28 小时。

三个里最推荐 `PRD-SET-005`：它不动后端与数据层，一天到两天能走完实现、正反例与截图证据，适合作为流程与判据的样板。

## 3. 口径冲突与不确定项

1. **P2 状态已按实现与测试证据复核（2026-11-27）**。提交 `729c07c` 曾称 31 条 AC、542 条断言全部通过、签收人 `p2-accept`，但当时六处实现状态行未变；本次逐点复核后，`PRD-TASK-001/002/003/005` 判 `implemented`，`PRD-TASK-004` 与 `PRD-TASK-006` 判 `partial`（004 的 `AC-TASK-004-01` 仍用请求体 flag 建方案，C4 无对话证据；006 的 `/api/tasks/{id}/runtime` 仍硬编码预算）。`.tmp/p2-accept/final-r4.md` 的修复前结论与 `.tmp/p2-accept/r5-batch.json` 的 31/31 pass、542 条断言（修复后）分别记录；逐点证据见 `.tmp/p2-status/P2-STATUS.md`。
2. **`docs/product/TASK-FUNCTIONS.md` 的 P2 六行已同步（2026-11-27 第三轮）**。001/002/003/005 改为“已实现”，004/006 保持“部分实现”；§3.3、§4.8、§4.9、C-04 与 C-09 一并更新。C-02、C-03、C-05、C-06 仍是旧裁决文字，未追改。
3. **两个状态轴容易被当成一个**。`TREE.md` 第 2 节同时给 implemented/partial/unimplemented 与 covered/partial/gap，前者是"有没有实现"，后者是"六类产物与证据齐不齐"；P2–P10 的 covered 为 0 不等于这些域零实现，本报告第一节只用实现状态轴。
4. **`TREE-FULL.md` 自述有推断成分**。该文件在 P4 一节写"全文唯一一处推断"，即 P4 四条按 P0 主路径优先分配（`docs/product/TREE-FULL.md:97`），P4 的逐条状态因此不是直接抄自 spec。
5. **未实现判定混用了两种理由**。`SPEC-GAP.md:16` 把 `PRD-TOOL-003` 记入 12 个未实现项时写的是"按后端无实现/测试口径"，即有的点因为无代码、有的点因为无测试，判定理由不统一；本报告无法从文件里区分每条究竟缺哪一样。
6. **未验证**。本次没有复跑 P2 的 31 条 AC，也没有核对 `.tmp/p2-accept/r5-batch.json` 与提交说明是否一致；三个候选的工时是按改动层数估的，未做过实际切片。
