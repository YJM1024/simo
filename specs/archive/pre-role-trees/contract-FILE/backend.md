# FILE 域后端长期规范

- 域代码：FILE
- 版本：v0.1.0
- 日期：2026-11-29
- 来源变更：CHG-FILE-001
- 状态：候选稿

## 1 模块边界

| 文件 | 层级 | 职责 | 来源 |
|---|---|---|---|
| backend/internal/modules/chat/files.go | 接口处理 | 校验会话与 kind，聚合三类文件，去重排序后输出 | backend.md:23、32、97 |
| backend/internal/modules/chat/module.go | 模块装配 | 把 GET /api/sessions/{id}/files 注册到 chat 模块 | backend.md:23；code-map.md:12 |
| backend/internal/platform/httpserver/server.go | 平台基础设施 | 提供本端点专用的对象错误信封，旧错误函数行为不变 | backend.md:25、46、99 |
| backend/internal/modules/chat/files_test.go | 单元测试 | 直接调用 handler，覆盖参数、聚合、去重、排序与错误分支 | backend.md:24、98 |
| backend/cmd/simo/m11_test.go | 集成测试 | 通过 httptest 断言端点行为与过滤结果 | backend.md:26、100 |

chat 模块只依赖 platform/httpserver、会话服务与 store，不反向依赖 tasks 模块；SQL 编排留在 chat 模块，handler 负责参数校验、查询编排、去重排序与响应（来源：backend.md:23、79）。

## 2 端点契约

| 项 | 契约 | 来源 |
|---|---|---|
| 方法与路径 | GET /api/sessions/{sessionId}/files | backend.md:32 |
| 请求参数 | kind 可选，只接受空串、artifact、upload、workspace；无分页、搜索、排序参数 | backend.md:32 |
| 成功响应 | `{ok:true,files:[...],total:N}` | backend.md:32 |
| 文件字段 | 每项九字段：`id/kind/name/mime/size/createdAt/source/previewUrl/downloadUrl` | backend.md:32 |
| 空结果 | files 序列化为 `[]`，total=0，不返回 null | backend.md:32 |
| 数量关系 | total 等于去重后的文件条数，且等于 files.length | backend.md:42 |
| 迁移 | 无数据库迁移 | backend.md:32 |

kind 为空串时聚合三类；kind 为某一类时只查该类；其它值在查询前返回 400（来源：backend.md:36、44）。

## 3 三类聚合

| kind | 数据来源与匹配 | 归类条件 | source.path 与 id | 来源 |
|---|---|---|---|---|
| artifact | 任务产物表连接任务表，按任务所属会话或 session: 前缀任务 ID 匹配会话 | storage_scope 为空或 legacy_artifacts，且 rel_path 非空 | path 为 artifacts/<rel_path>；id 为 file-artifact-<行id> | backend.md:37 |
| workspace | 同一任务产物连接条件 | storage_scope 为 workspace，且 workspace_rel_path 非空 | path 为 workspace/<workspace_rel_path>；id 为 file-artifact-<行id> | backend.md:38 |
| upload | 上传表按 session_id 匹配会话 | 上传记录本身归属该会话 | path 为 workspace/<rel_path>；id 为 file-upload-<行id> | backend.md:39 |

每条记录的 kind 取 artifact、workspace、upload 三值之一；路径分隔符统一为正斜杠（来源：backend.md:40-41）。

上传记录的 source.messageId 取该上传在消息附件表中最早一条关联消息的 ID，没有关联时为空串（来源：backend.md:39）。

## 4 去重、排序与 total

- 去重键为转小写后的完整 source.path，并去掉开头的 ./；重复项保留先出现者（来源：backend.md:41）。
- 三类结果合并后统一排序一次，先按 createdAt 升序，相同再按 id 升序（来源：backend.md:42）。
- total 在去重后计算，必须等于最终 files 的长度；分页不参与该端点（来源：backend.md:32、42）。
- 筛选只改变结果集，不改变排序与去重规则；kind 为空串时三类都参与（来源：backend.md:36-42）。
- 空会话返回 files 为空数组、total=0，不返回错误（来源：backend.md:32）。

## 5 预览与下载 URL

| kind | previewUrl | downloadUrl | 来源 |
|---|---|---|---|
| artifact | /api/artifacts/<id>/content?source=files | /api/artifacts/<id>/content?download=1&source=files | backend.md:44 |
| workspace | 同 artifact 的内容端点规则 | 同 artifact 的下载规则 | backend.md:44 |
| upload | /api/uploads/<id> | 同 previewUrl | backend.md:44 |

URL 使用文件 id 而非 source.path；source=files 标识请求来自文件页（来源：backend.md:44）。

## 6 错误与错误信封

FILE 域有两个必须逐字保持的领域错误：

| HTTP | 场景 | 来源 |
|---|---|---|
| 400 | 非法 kind | backend.md:44、53 |
| 404 | 会话不存在 | backend.md:54 |

两条 error.message 逐字为 `kind 只支持 artifact|upload|workspace` 与 `会话不存在`（来源：backend.md:44、53-54）。

边界错误：sessionId 非法返回 400「sessionId 非法」；查询或扫描失败返回 500「读取文件失败」，code 为 internal，不返回部分结果（来源：backend.md:52、55）。

错误信封只作用于本端点：返回 `{"ok":false,"error":{"message":"...","code":"..."}}`；WriteError 与 WriteErrorCode 仍输出字符串 error，其它端点与既有测试不受影响（来源：backend.md:46、58）。

本端点不返回 403；FILE 域不设权限模型（来源：backend.md:56）。

## 7 数据来源与迁移

| 数据 | 表或字段 | 用途 | 来源 |
|---|---|---|---|
| 会话存在性 | sessions.id | 不存在时返回 404，不返回空列表 | backend.md:36、54 |
| 任务产物 | task_artifacts 的 task_id、rel_path、storage_scope、workspace_rel_path | 区分 artifact 与 workspace | backend.md:37-38 |
| 任务归属 | tasks.id、tasks.session_id | 把产物关联到会话 | backend.md:37-38 |
| 上传 | uploads 的 session_id、rel_path、id | 聚合上传类文件 | backend.md:39 |
| 消息附件 | message_attachments 按 upload_id 取最早消息 | 生成 source.messageId | backend.md:39 |

现有表结构已覆盖上述字段，不需要新增迁移；message_attachments 只有 message_id 索引，按 upload_id 取最早消息会走小表扫描（来源：backend.md:32；code-map.md:15、26）。

## 8 不变量与规范

| 项 | 约束 | 来源 |
|---|---|---|
| 字段命名 | JSON 字段 camelCase，与文件行结构一致；kind 值小写单数 | backend.md:79 |
| 成功响应 | 统一 WriteJSON 200；不新增分页字段 | backend.md:79 |
| 错误响应 | 本端点只经对象信封函数；其它端点保持字符串 error | backend.md:46、79 |
| 依赖方向 | chat 只依赖 httpserver、会话服务与 store，不 import tasks | backend.md:23、79 |
| 部分结果 | 查询失败返回 500，不返回已取到的部分文件 | backend.md:55 |
| 路径 | 三类 source.path 前缀固定，分隔符统一正斜杠 | backend.md:37-41 |
| 去重与计数 | 去重先于计数；total 与 files.length 一致 | backend.md:41-42 |

## 9 测试契约

| 层级 | 必须覆盖 | 来源 |
|---|---|---|
| 单元 | sessionId 非法、会话不存在、kind 非法、空结果、三类合并、去重、createdAt 排序、查询失败 500 | backend.md:64、98 |
| 集成 | 主路径 2 个 legacy artifact 加 1 个 upload、total=3；workspace 过滤；去重；排序；空会话；400；404；500 | backend.md:64、100 |
| 夹具 | 主路径直接写 2 行 task_artifacts 与 1 行 upload，并写出对应产物文件；mock 工作流产物不作为主路径数据 | backend.md:64 |
| 覆盖率 | 改动行覆盖率不低于 95%，未改动行与文件不计分母；单元与集成分别计算 | backend.md:70-71 |
| 通过标准 | 单元与集成全部通过，无 fail，skip 不计为通过 | backend.md:72 |

## 10 来源与维护

本文件依据变更包内 backend.md 第 23-26、32-46、52-58、64、70-73、79、97-100 行整理；接口形状、错误文案与字段列表以本文件为准，文件与符号位置以 `code-map.md` 为准。
