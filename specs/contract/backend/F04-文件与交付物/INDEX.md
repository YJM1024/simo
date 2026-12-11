# F04 文件与交付物 · 后端分类 INDEX

| 字段 | 取值 |
|---|---|
| 对象 | `F04` |
| 文件类型 | `分类 INDEX` |
| owner 角色 | 后端 |
| 版本 | `v1.0` |
| 最近变更号 | `CHG-MIG-001` |
| 更新时间 | `2026-12-10` |

## 本层范围

本分类覆盖 P4 文件与交付物的后端契约，包括会话文件聚合、上传与附件、交付物、预览与下载、工作区隔离与文件生成，共 6 个功能点。
材料来自 `specs/contract/FILE/backend.md`，该契约只给出会话文件列表端点及其聚合、去重、URL 与错误规则；`FP-F04-002`、`FP-F04-005` 只覆盖一部分，`FP-F04-003`、`FP-F04-006` 没有对应接口。

## 功能点清单

| 功能点 | 名称 | 来源行号 | 材料 |
|---|---|---|---|
| `FP-F04-001` | 会话文件聚合与列表 | 9-33、35-53、65-92、94-104 | 有材料 |
| `FP-F04-002` | 上传与附件 | 41、45、49-53、61、82-104 | 部分材料 |
| `FP-F04-003` | 交付物卡片与列表 | — | N/A：后端契约无对应接口，批准人：用户 |
| `FP-F04-004` | 预览与下载 | 55-63 | 有材料 |
| `FP-F04-005` | 工作区目录与输出隔离 | 37-43、49-53、82-104 | 部分材料 |
| `FP-F04-006` | 文件生成（PDF/Office/图片） | — | N/A：后端契约无对应接口，批准人：用户 |

### FP-F04-001 会话文件聚合与列表

- 方法与路径：`GET /api/sessions/{sessionId}/files`，只有这一个端点，无分页、搜索或排序参数，也不需要数据库迁移。
- 请求参数：`kind` 可选，只接受空串、`artifact`、`upload`、`workspace`；空串聚合三类，单值只查该类，其它值在查询前返回 400。
- 成功响应：200 `{ok:true,files:[...],total:N}`；空结果 `files` 序列化为 `[]`、`total=0`，不返回 null。
- 文件字段：每项九字段 `id`、`kind`、`name`、`mime`、`size`、`createdAt`、`source`、`previewUrl`、`downloadUrl`；`kind` 取 `artifact`、`workspace`、`upload` 三值之一，小写单数。
- artifact 类：`task_artifacts` 连接 `tasks`，按任务所属会话或 `session:` 前缀任务 ID 匹配会话；`storage_scope` 为空或为 `legacy_artifacts`，且 `rel_path` 非空时归此类，`source.path` 为 `artifacts/<rel_path>`，`id` 为 `file-artifact-<行id>`。
- workspace 类：同一连接条件；`storage_scope` 为 `workspace` 且 `workspace_rel_path` 非空时归此类，`source.path` 为 `workspace/<workspace_rel_path>`，`id` 为 `file-artifact-<行id>`。
- upload 类：`uploads` 按 `session_id` 匹配会话；`source.path` 为 `workspace/<rel_path>`，`id` 为 `file-upload-<行id>`。
- 上传来源消息：`source.messageId` 取该上传在 `message_attachments` 中最早一条关联消息的 ID，没有关联时为空串。
- 去重：键为转小写后的完整 `source.path`，并去掉开头的 `./`；重复项保留先出现者。
- 排序与计数：三类合并后统一排序一次，先按 `createdAt` 升序，相同再按 `id` 升序；`total` 在去重后计算，必须等于 `files.length`，分页不参与该端点。
- 筛选与空会话：筛选只改变结果集，不改变排序与去重规则；`kind` 为空串时三类都参与；空会话返回空数组与 `total=0`，不返回错误。
- 错误码：非法 `kind` 返回 400「kind 只支持 artifact|upload|workspace」；`sessionId` 非法返回 400「sessionId 非法」；会话不存在返回 404「会话不存在」；查询或扫描失败返回 500「读取文件失败」，code 为 `internal`，不返回部分结果；本端点不返回 403，FILE 域不设权限模型。
- 错误信封：本端点错误只经专用对象信封 `{"ok":false,"error":{"message":"...","code":"..."}}`；成功统一 `WriteJSON` 200；`WriteError` 与 `WriteErrorCode` 仍输出字符串 error，其它端点与既有测试不受影响。
- 模块边界：chat 模块只依赖 platform/httpserver、会话服务与 store，不反向依赖 tasks 模块；SQL 编排留在 chat 模块，handler 负责参数校验、查询编排、去重排序与响应。
- 来源：`specs/contract/FILE/backend.md:9-33、35-53、65-92、94-104`。

### FP-F04-002 上传与附件

- 材料范围：部分材料，本契约只覆盖文件列表上的上传记录（`kind=upload`），不覆盖上传接口本体。
- 数据表：`uploads` 按 `session_id` 匹配会话，字段为 `id`、`session_id`、`rel_path`；`message_attachments` 按 `upload_id` 取最早一条关联消息。
- 归类条件：上传记录本身归属该会话即算一个 upload 项，不依赖任务归属。
- 路径与标识：`source.path` 为 `workspace/<rel_path>`，`id` 为 `file-upload-<行id>`，路径分隔符统一正斜杠。
- 来源消息：`source.messageId` 取最早关联消息 id，没有关联时为空串。
- 响应字段：upload 项沿用 FP-F04-001 的九字段，其中 `source.path`、`id`、`source.messageId`、`previewUrl`、`downloadUrl` 按本节规则生成。
- 预览与下载：`previewUrl` 与 `downloadUrl` 相同，均为 `/api/uploads/<id>`。
- 合并规则：上传项与 artifact、workspace 两类合并后统一去重、排序；去重键为小写完整 `source.path`，保留先出现者；`total` 包含去重后的上传项。
- 空结果：没有上传记录时该会话仍返回 200，upload 项不出现，`total` 与 `files.length` 一致。
- 错误码：文件列表错误为 400 非法 `kind`、400「sessionId 非法」、404「会话不存在」、500「读取文件失败」；上传接口本身的错误不在本契约，测试不能按本文件断言。
- 数据限制：现有表结构覆盖所需字段，不需要新增迁移；`message_attachments` 只有 `message_id` 索引，按 `upload_id` 取最早消息会走小表扫描。
- 未覆盖：上传请求格式、multipart 解析、附件大小与数量限制、附件归属校验、上传失败分支需要另找材料。
- 来源：`specs/contract/FILE/backend.md:41、45、49-53、61、82-92、98-104`。

### FP-F04-004 预览与下载

- 接口与路径：本契约不新增预览或下载端点，只规定文件列表每一项返回的 `previewUrl` 与 `downloadUrl`。
- artifact 地址：预览为 `/api/artifacts/<id>/content?source=files`，下载为 `/api/artifacts/<id>/content?download=1&source=files`。
- workspace 地址：沿用 artifact 的内容端点规则，预览带 `source=files`，下载追加 `download=1`。
- upload 地址：预览与下载都为 `/api/uploads/<id>`，不带 `download` 参数。
- 字段构造：URL 使用文件 `id` 而非 `source.path`；`source=files` 标识请求来自文件页。
- 不变量：地址与 `kind` 一一对应；列表只返回地址，不内联文件内容；三类地址前缀固定。
- 错误：文件列表的 400、404、500 规则见 FP-F04-001；内容端点自身的错误与下载行为不在本契约。
- 来源：`specs/contract/FILE/backend.md:55-63、94-104`。

### FP-F04-005 工作区目录与输出隔离

- 材料范围：部分材料，本契约只覆盖文件列表中的工作区文件类（`kind=workspace`）。
- 数据表：`task_artifacts` 的 `task_id`、`rel_path`、`storage_scope`、`workspace_rel_path`；连接 `tasks` 的 `id`、`session_id` 确定会话归属。
- 归类条件：`storage_scope` 为 `workspace` 且 `workspace_rel_path` 非空时归 workspace；`storage_scope` 为空或为 `legacy_artifacts`，且 `rel_path` 非空时归 artifact。
- 匹配范围：产物按任务所属会话或 `session:` 前缀任务 ID 匹配会话，跨会话产物不进入本会话列表。
- 路径：`source.path` 为 `workspace/<workspace_rel_path>`，分隔符统一正斜杠；与 artifact 的 `artifacts/<rel_path>` 前缀区分。
- 标识：workspace 项 `id` 为 `file-artifact-<行id>`，与 artifact 项使用同一构造规则。
- 响应字段：workspace 项沿用 FP-F04-001 的九字段，其中 `source.path` 与 `id` 按工作区规则生成，其余字段与产物项同构。
- 去重与排序：工作区文件参与三类合并，按小写完整 `source.path` 去重、保留先出现者，再按 `createdAt` 与 `id` 升序。
- 不变量：同一行只归一类；`workspace_rel_path` 为空的行不进入 workspace 类；`total` 包含去重后的工作区文件；现有表结构不需要迁移。
- 错误码：文件列表错误沿用 FP-F04-001 的 400、404、500；工作区类没有独立错误码。
- 未覆盖：工作区根目录边界、越界拒绝、输出隔离与清理规则不在本契约，需要另找材料。
- 来源：`specs/contract/FILE/backend.md:37-43、49-53、82-92、94-104`。

## 变更历史

| 变更号 | 日期 | 变更摘要 |
|---|---|---|
| `CHG-MIG-001` | `2026-12-10` | 建 F04 分类索引，按契约登记 6 个功能点，2 条 N/A、2 条部分材料。 |
