# 前端长期 spec · F01 会话与消息

| 字段 | 取值 |
|---|---|
| 对象 | `F01` |
| 文件类型 | `分类 INDEX` |
| owner 角色 | `前端` |
| 版本 | `v1.0` |
| 最近变更号 | `CHG-MIG-001` |
| 更新时间 | `2026-12-10` |

## 本层范围

本层覆盖会话域（P1-CONV）的前端契约，含会话树与生命周期、搜索、消息流、发送与流式、输入快捷键、祖先消息加载、右栏投影、会话内任务与编排，以及 WS 连接、多标签同步、发送模式同步、未读游标四项同步能力。材料来自 `specs/frontend/P1-CONV/spec.md`，本层只登记组件与状态要点、接口消费与可测断言，不抄实现细节。

## 功能点清单

| 编号 | 名称 | 概要 |
|---|---|---|
| `FP-F01-001` | 会话树与主会话 | 树加载、active 选中与置顶入口 |
| `FP-F01-002` | 会话生命周期 | 新建、重命名、归档、恢复与删除 |
| `FP-F01-003` | 会话搜索与未读 | 标题搜索、防抖与服务端搜索缺口 |
| `FP-F01-004` | 消息流与渲染 | 消息渲染、交互卡片与分页缺口 |
| `FP-F01-005` | 发送·流式·断线重连 | 发送串行、流式增量与重连补拉 |
| `FP-F01-006` | Composer 输入与快捷键 | 输入模式、快捷键与输入法保护 |
| `FP-F01-007` | 祖先消息整级加载 | 祖先链加载、时间轴与跳转 |
| `FP-F01-008` | 右栏会话投影 | 投影四态、任务定位与草稿占位 |
| `FP-F01-009` | 会话内任务与编排 | 右栏三标签、任务卡与只读详情 |
| `FP-F01-010` | WS 连接与重连 | 连接态、事件去重与续传 |
| `FP-F01-011` | 多标签状态同步 | 三类跨标签广播与并发语义 |
| `FP-F01-012` | 发送模式跨标签同步 | 本地持久化与双通道同步 |
| `FP-F01-013` | 未读与已读游标 | 会话级未读点与已读清除 |

## 功能点概要

### FP-F01-001 会话树与主会话

- 组件与状态：`App` 持 `sessions`、`sessionsLoading`、`sessionsError` 与 `activeId`（初值 `main`）；`Sidebar` 按层渲染树，行菜单承载置顶与归档，active 不在新树时回落第一个会话。
- 接口与断言：树走 `GET /api/sessions/tree`，置顶走 `POST /api/sessions/{id}/pin` 与 `/unpin`（入口待接线）；断言：行可点且 Enter 可切换、只有非主会话非草稿非归档才渲染置顶项、失败出 toast 且不本地改顺序。
- 来源：`specs/frontend/P1-CONV/spec.md:115-196`。

### FP-F01-002 会话生命周期

- 组件与状态：新建在 `.ws` 区加号按钮，重命名在行内双击，归档在行尾菜单，删除现状没有入口；`App` 持会话列表，新建乐观插入，归档成功后才重拉树。
- 接口与断言：`POST /api/sessions`、`PATCH /api/sessions/{id}`、`POST /api/sessions/{id}/archive` 与 `/unarchive`，删除目标 `DELETE /api/sessions/{id}`（现状固定 403）；断言： Enter 提交与 Escape 取消、空标题不提交、归档后只读、删除二次确认含会话名与子会话数、取消不发请求、主会话不渲染删除项。
- 来源：`specs/frontend/P1-CONV/spec.md:199-266`。

### FP-F01-003 会话搜索与未读

- 组件与状态：搜索框在 `Sidebar` 的 `.search`，过滤在 `Sidebar` 内完成，`App` 持 `searchQuery`、`searchIds`、`searching`，输入经 250ms 防抖，清空后恢复完整树。
- 接口与断言：现状调 `GET /api/messages/search?q=`，目标改为 `GET /api/sessions?q=`；断言：搜索中、无匹配、失败三种文案互相区分，失败显示错误与重试，未读本轮不写本地也不写服务端。
- 来源：`specs/frontend/P1-CONV/spec.md:270-327`。

### FP-F01-004 消息流与渲染

- 组件与状态：`ConversationPanel` 承载唯一滚动容器，`MessageItem` 渲染消息、复制与分类标签，`CardBlock` 渲染交互卡片；祖先与当前消息按 id 去重并按 `at` 排序后合并。
- 接口与断言：`GET /api/messages?sessionId=&limit=100` 与卡片动作 `POST /api/cards/{cardId}/actions/{actionId}`；断言：四态与重试、角色与分类标签、复制三态与降级、375 档不横向溢出。`hasMore` 未被消费，分页与无 category 不渲染标签两条未实现。
- 来源：`specs/frontend/P1-CONV/spec.md:331-391`。

### FP-F01-005 发送·流式·断线重连

- 组件与状态：`Composer` 持输入、发送中与错误提示，`App` 用 `sendingRef` 保证同一时刻只有一个发送在途；流式期间显示停止按钮。
- 接口与断言：`POST /api/chat` 返回 202，`GET /api/ws` 收 `reply.delta`、`message.created`、`reply.done` 与 `message.done`；断言：失败回填原文、停止后迟到帧被丢弃、断线重连补拉消息。`clientMutationId` 每次生成新值，重试不复用。
- 来源：`specs/frontend/P1-CONV/spec.md:395-460`。

### FP-F01-006 Composer 输入与快捷键

- 组件与状态：`Composer` 的 `textarea` 与 20×20 模式切换按钮，`sendMode` 取 `enter` 或 `shift-enter`，只存组件本地态。
- 存储与断言：`localStorage['simo.composer.sendMode']` 为唯一持久化键，legacy `simo.composer.send-mode` 读一次后迁移删除；断言：两种模式的 Enter 与 Shift+Enter 行为反转、Ctrl 或 ⌘+Enter 都发送、输入法组合中与结束后 50ms 内不发送、禁用时不渲染切换按钮。
- 来源：`specs/frontend/P1-CONV/spec.md:464-522`。

### FP-F01-007 祖先消息整级加载

- 组件与状态：`TimelineGroups` 与 `TimelineTip` 构成左侧时间轴，`App` 持 `ancestorMessages`、`ancestorLoading`、`ancestorError` 与 `emptyAncestorIds`，沿 `parentId` 找上级并用 `visitedAncestorIds` 防环。
- 接口与断言：`GET /api/sessions/{id}/messages?scope=all`；断言：整列 44px 命中与最近刻度映射、方向键与 Home/End 移动焦点、413/403/空三种文案、跳转落点小于 4px，时间轴只在 900 至 1500px 显示。
- 来源：`specs/frontend/P1-CONV/spec.md:526-593`。

### FP-F01-008 右栏会话投影

- 组件与状态：`RightPanel` 转发到 `OverviewPanel`，渲染状态行、目标、输入、执行会话与交付物；`App` 持 `projection`、`rightLoading`、`rightError`，切会话先清空再拉取。
- 接口与断言：`GET /api/sessions/{id}/spec-projection?taskLimit=3`，响应带 ETag 但 304 未处理；断言：四态文案、任务定位的 1.2s 高亮、无会话时 `data-session` 为空串。「未开始」组恒空，草稿占位与物化后补拉未实现。
- 来源：`specs/frontend/P1-CONV/spec.md:597-678`。

### FP-F01-009 会话内任务与编排

- 组件与状态：右栏升级为概览、任务、交付物三标签，新增 `TasksTab`、`DeliverablesTab`、`TaskDetailLayer`、`TaskGraphDialog`、`TaskMessageCard` 等；标签、筛选、滚动与折叠记忆按会话存在 `App`。
- 接口与断言：任务列表、任务详情、任务图与交付物分别读 N2、N3、N8、N9，WS 的 `task.created`、`task.updated` 等事件做增量合并；断言：只读约束（详情写入口 0 个）、角标 1 至 9 显示数字且 10 以上显示 `9+`、0 不渲染、筛选四片、详情覆盖中栏时边缘差不超过 1px。
- 来源：`specs/frontend/P1-CONV/spec.md:1039-1543`。

### FP-F01-010 WS 连接与重连

- 组件与状态：无独立组件，连接由 `App` 的 effect 持有，文案在顶栏、左栏 `.ws` 与 `StatusBar` 三处展示；状态只有 `open` 与 `reconnecting`。
- 接口与断言：`GET /api/ws?sessionId=`，首帧订阅带 `since`，重连从 800ms 起按 1.8 倍递增、上限 5000ms；断言：事件按 `seq` 与 `type:id` 去重、重连后补拉、三处文案与连接态一一对应。产品要求的 `closed` 第三态不可见。
- 来源：`specs/frontend/P1-CONV/spec.md:682-739`。

### FP-F01-011 多标签状态同步

- 组件与状态：无 UI，载体是 `tabsync.ts` 与 `App` 的 `useTabSync`；切会话、祖先链变化、已读游标三类广播都在这里读写。
- 通道与断言：通道为 `BroadcastChannel('simo.tab-sync.v1')`，同一 `at` 用 `tabId` 字典序决胜；断言：回声抑制、祖先链按 `chain.join('|')` 去重、无通道时静默降级，`opId` 未参与去重且真实双标签证据只覆盖一部分。
- 来源：`specs/frontend/P1-CONV/spec.md:743-804`。

### FP-F01-012 发送模式跨标签同步

- 组件与状态：唯一载体是 `Composer` 的模式按钮与提示区，跨标签不产生新 UI，另一标签的可观察后果是 `aria-pressed` 与提示文案跟随。
- 存储与断言：持久化用 `localStorage['simo.composer.sendMode']`，读取同时订阅 BroadcastChannel 与 `storage` 事件；断言：同标签立即生效、跨标签键盘行为同步、收到远端后不二次广播。`storage` 通道与无死循环缺单测。
- 来源：`specs/frontend/P1-CONV/spec.md:808-862`。

### FP-F01-013 未读与已读游标

- 组件与状态：现状未读只表现为「回到底部 · N 条新消息」按钮，左栏行没有未读标记；目标在 `Sidebar` 行内新增会话级未读点，`App` 用按会话的布尔记录。
- 数据与断言：非 active 会话收到新消息置位，进入会话或收到 `read_cursor_changed` 清除，刷新清空不持久化；断言：进入即清且首次渲染不闪、不出现数字与全站汇总、归档行未读点仍可见。WS 消息事件载荷缺 `sessionId`。
- 来源：`specs/frontend/P1-CONV/spec.md:866-924`。

## 变更历史

| 变更号 | 日期 | 变更摘要 |
|---|---|---|
| `CHG-MIG-001` | `2026-12-10` | 把会话域 13 个功能点的前端概要从 `P1-CONV/spec.md` 迁入本层，建立清单与逐点小节。 |
