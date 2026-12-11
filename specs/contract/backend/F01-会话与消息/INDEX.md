# F01 会话与消息 · 后端分类 INDEX

| 字段 | 取值 |
|---|---|
| 对象 | `F01` |
| 文件类型 | `分类 INDEX` |
| owner 角色 | 后端 |
| 版本 | `v1.0` |
| 最近变更号 | `CHG-MIG-001` |
| 更新时间 | `2026-12-10` |

## 本层范围

本分类覆盖会话树与生命周期、搜索、消息流、发送与流式、Composer、祖先消息、右栏投影、会话内任务、WS 重连与多标签同步，共 13 个功能点；材料来自后端长期 spec `specs/backend/P1-CONV/spec.md`。
其中 `FP-F01-006`、`FP-F01-011`、`FP-F01-012` 源标 N/A，`FP-F01-013` 的两份材料结论不一致，按待定处理。

## 功能点清单

| 功能点 | 名称 | 来源行号 | 材料 |
|---|---|---|---|
| `FP-F01-001` | 会话树与主会话 | 51-113 | 有材料 |
| `FP-F01-002` | 会话生命周期 | 114-175 | 有材料 |
| `FP-F01-003` | 会话搜索与未读 | 177-224 | 有材料 |
| `FP-F01-004` | 消息流与渲染 | 226-294 | 有材料 |
| `FP-F01-005` | 发送·流式·断线重连 | 296-392 | 有材料 |
| `FP-F01-006` | Composer 输入与快捷键 | 394-407 | N/A：源 spec 标注后端不涉及 |
| `FP-F01-007` | 祖先消息整级加载 | 410-459 | 有材料 |
| `FP-F01-008` | 右栏会话投影 | 462-534 | 有材料 |
| `FP-F01-009` | 会话内任务与编排 | 762-1285 | 有材料 |
| `FP-F01-010` | WS 连接与重连 | 537-618 | 有材料 |
| `FP-F01-011` | 多标签状态同步 | 620-633 | N/A：源 spec 标注后端不涉及 |
| `FP-F01-012` | 发送模式跨标签同步 | 636-649 | N/A：源 spec 标注后端不涉及 |
| `FP-F01-013` | 未读与已读游标 | 652-663 | 待定 |

### FP-F01-001 会话树与主会话

- 接口：`GET /api/sessions`、`GET /api/sessions/tree`、`POST /api/sessions`、`PATCH /api/sessions/{id}`、`POST /api/sessions/{id}/pin` 与 `unpin` 六条路由；列表项带会话自身消息数，按置顶、创建时间、id 排序。
- 数据模型：`sessions` 表承载父子关系、归档与置顶字段，`specs` 与会话一对一；草稿只存内存，首条消息触发单事务物化。
- 不变量：`main` 为唯一根且建树防环；同一会话树最多一个草稿且不出现在列表；父会话归档后拒绝新建子会话。
- 来源：`specs/backend/P1-CONV/spec.md:51-113`。

### FP-F01-002 会话生命周期

- 接口：`POST /api/sessions/{id}/archive` 与 `unarchive`；删除是产品显式非目标，`DELETE /api/sessions/{id}` 固定返回 403 作为保护性占位。
- 数据模型：`sessions.archived` 与 `specs.status` 在归档、恢复时同步切换；`CanArchive` 只读任务与验收键，不写库。
- 不变量：`main` 不可归档（409 `main_session_protected`）；归档幂等且会话转为只读；存在 queued/running 任务或缺验收证据时归档被阻断并返回 `blockers`。
- 来源：`specs/backend/P1-CONV/spec.md:114-175`。

### FP-F01-003 会话搜索与未读

- 接口：`GET /api/sessions?q=` 按标题搜索，可与 `pinned` 组合；`GET /api/messages/search` 保留正文搜索，最多 50 条，无分页。
- 数据模型：搜索复用 `sessions.title` 与 `messages.text`，`%q%` 走全表扫描且无标题索引；未读没有表与字段。
- 不变量：空 `q` 等价全量，命中范围含归档与子会话；消息搜索恒排除 `internal=1`；未命中返回空数组，`pinned` 非法返回 400。
- 来源：`specs/backend/P1-CONV/spec.md:177-224`。

### FP-F01-004 消息流与渲染

- 接口：`GET /api/messages` 支持 `limit` 与 `before` 分页，`GET /api/sessions/{id}/messages` 与 `/messages/all` 返回全量；三类编辑路由固定 400 `edit_disabled`。
- 数据模型：`messages` 通过增量迁移承载任务、分类、引用、完成时间与 `internal` 字段，附件与卡片随消息投影下发。
- 不变量：对外消息不含 `internal=1`；按发生时间与插入顺序稳定排序；全量超过 50000 条返回 413，不截断；消息正文不可改写。
- 来源：`specs/backend/P1-CONV/spec.md:226-294`。

### FP-F01-005 发送·流式·断线重连

- 接口：`POST /api/chat` 返回 202，支持 `clientMutationId` 幂等；WS `chat` 发送，`correct` 用于停止、重答与拒绝编辑。
- 数据模型：`client_mutations` 以幂等键为主键，7 天 TTL 由写路径顺带清理；用户消息与占位回复在同一 turn 写入。
- 不变量：同键重试返回首条消息 id，并发同键只落一条；turn 创建失败释放占位；后端不串行化同会话的并发 turn。
- 来源：`specs/backend/P1-CONV/spec.md:296-392`。

### FP-F01-006 Composer 输入与快捷键

- `N/A：源 spec 标注后端不涉及，批准人：用户`
- 来源：`specs/backend/P1-CONV/spec.md:394-407`。

### FP-F01-007 祖先消息整级加载

- 接口：`GET /api/sessions/{id}/messages/all` 接受 `scope=all`，返回单会话全量消息、归档标志与总数，不返回分页字段。
- 数据模型：只读 `messages`，按发生时间与插入顺序排序；无新增表或迁移，祖先链由前端逐级请求后合并。
- 不变量：只返回目标会话的消息，不含父会话与子会话；超过 50000 条返回 413 `messages_too_many`；归档会话仍可读取，不返回 403。
- 来源：`specs/backend/P1-CONV/spec.md:410-459`。

### FP-F01-008 右栏会话投影

- 接口：`GET /api/sessions/{id}/spec-projection` 接受 `taskLimit`，响应带 `ETag`，`If-None-Match` 命中时返回 304。
- 数据模型：只读 `specs`、`tasks`、`task_artifacts`、`approvals` 与消息卡片，输出状态、任务三组、交付物、待确认项与链接。
- 不变量：纯读接口；`ETag` 由响应内容摘要决定，任一被投影数据变化都会失效；归档会话强制为 `archived`；交付物固定最多 3 条，与产品 8 条冲突未裁决；`inputs` 恒为空，尚未实现。
- 来源：`specs/backend/P1-CONV/spec.md:462-534`。

### FP-F01-009 会话内任务与编排

- 接口：九个会话内任务接口覆盖创建、列表、详情、取消、重试、确认、恢复、任务图与交付物；另有五个旧接口改造与七类 `task.*` WS 事件。
- 数据模型：`tasks` 扩列，新建步骤、轨迹、批次、依赖四张表，`messages` 增加批次字段；任务卡片作为普通消息落库。
- 不变量：任务只属发起会话，跨会话返回 404；批量创建 1 至 12 个且单事务提交；八种存储状态映射四种展示态；三类等待没有系统超时；取消与重试使用条件更新。
- 来源：`specs/backend/P1-CONV/spec.md:762-1285`。

### FP-F01-010 WS 连接与重连

- 接口：`GET /api/ws` 升级后先发 `hello`，客户端帧为订阅、发送、修正与心跳；服务端事件白名单覆盖消息、任务、工作流、视图、团队与卡片。
- 数据模型：`events` 以自增 id 永久保留并支持按 `since` 回放；消息与 turn 状态落库，WS 只承担通知。
- 不变量：单连接单订阅且重复订阅被忽略；先订阅再回放并按事件 id 去重，事件 id 单调、多客户端 fanout 一致；单连接缓冲 512 帧；归档会话只回错误帧。
- 来源：`specs/backend/P1-CONV/spec.md:537-618`。

### FP-F01-011 多标签状态同步

- `N/A：源 spec 标注后端不涉及，批准人：用户`
- 来源：`specs/backend/P1-CONV/spec.md:620-633`。

### FP-F01-012 发送模式跨标签同步

- `N/A：源 spec 标注后端不涉及，批准人：用户`
- 来源：`specs/backend/P1-CONV/spec.md:636-649`。

### FP-F01-013 未读与已读游标

- `待定：材料冲突`
- 源现状：源 spec 标注「待新增」，当前没有读游标表与接口，AC-SYNC-004-03 记为 `missing`。
- 产品材料：产品树把 `PRD-SYNC-004` 记为 `implemented` 与 `covered`，与源 spec 的现状不一致。
- 来源：`specs/backend/P1-CONV/spec.md:652-663`；`docs/product/TREE.md:132`。

## 变更历史

| 变更号 | 日期 | 变更摘要 |
|---|---|---|
| `CHG-MIG-001` | `2026-12-10` | 建 F01 分类索引，登记 FP-F01-001 至 013 的存量概要，3 条 N/A、1 条待定。 |
