# FILE 域代码地图

- 状态：草稿
- 维护人：架构
- 更新日期：2026-11-28
- 覆盖域：FILE（会话文件聚合与列表）
- 维护规则：每次收口按长期 spec 影响表回写本文件，行号以当次变更后的代码为准；路径先确认存在，符号名只写实际存在的。

| 路径 | 层级 | 职责一句话 | 关键符号（函数/类型/端点）与行号 | 依赖 | 最近变更 |
|---|---|---|---|---|---|
| backend/internal/modules/chat/files.go | 后端·接口处理 | 接收 `GET /api/sessions/{id}/files`，校验会话与 kind，聚合产物与上传并排序输出 | `sessionFile` :10；`handleSessionFiles` :23；400 sessionId 非法 :26；404 会话不存在 :31；kind 白名单 :37；workspace 路径分支 :61-64；上传查询 :86-88；成功响应 :122；`filepathToSlash` :125 | `internal/platform/httpserver`、sessions 服务、store | N/A |
| backend/internal/modules/chat/module.go | 后端·模块装配 | 装配 chat 模块的依赖，并注册会话文件等 HTTP 路由 | `Module` :59；`sessions` 字段 :67；`New` :116；`Register` :180；路由 `GET /api/sessions/{id}/files` :188 | store、eventlog、llm、task/spec/session 服务 | N/A |
| backend/internal/platform/httpserver/server.go | 后端·平台基础设施 | 统一写 JSON 与错误信封，按状态码映射错误码 | `WriteJSON` :127；`WriteError` :134；`WriteErrorCode` :139；`codeForStatus` :147 | `net/http`、`encoding/json` | N/A |
| backend/internal/modules/tasks/migrations.go | 后端·数据库迁移 | 建任务与产物表，并补 workspace 存储范围两列 | `task_artifacts` 建表 :44-52；`idx_task_artifacts_task` :53；`idx_tasks_session` :29；`storage_scope` 与 `workspace_rel_path` 增列 :142-143 | SQLite | N/A |
| backend/internal/modules/chat/migrations.go | 后端·数据库迁移 | 建上传与消息附件表，支撑上传类文件的会话归属 | `uploads` 建表 :84-92；`idx_uploads_session` :95；`message_attachments` 建表 :98-107；`idx_message_attachments_message` :110（无 upload_id 索引） | SQLite | N/A |
| frontend/src/api.ts | 前端·传输层 | 封装 HTTP 请求，把非 2xx 响应归一成 `ApiError` | `ApiError` :3；`send` :16；`readBody` :25；`request` :68；`getSessionDeliverables` :475；`getDeliverables` :427 | `fetch`、`./types` | N/A |
| frontend/src/types.ts | 前端·类型 | 定义会话、任务、产物与交付物类型 | `Artifact` :124；`TaskFile` :252；`DeliverableGroup` :253；`DeliverablesPayload` :254 | 无 | N/A |
| frontend/src/components/library.tsx | 前端·组件 | 渲染右栏外壳、标签、状态块与交付物行 | `EmptyState` :1159；`LoadingState` :1168；`ErrorState` :1172；`DeliverableItem` :1176；`RightTab` :1238；`RIGHT_TABS` :1239；`OverviewContent` :1278；`RightPanelProps` :1439；`isDrawerRange` :1496；`RightPanel` :1500；标签渲染分支 :1624-1666 | React、`./tasks`、`../api` 类型、`../types` | N/A |
| frontend/src/app.tsx | 前端·编排 | 持有右栏标签状态，按标签触发数据加载与文件打开 | `rightTab` 状态 :185；交付物状态组 :212-216；`loadTabDeliverables` :639；`openTaskFile` :685；`changeRightTab` :831；`RightPanel` 调用 :1639-1660 | `./api`、`./components/library` 等组件 | N/A |
| frontend/src/components/components.css | 前端·样式 | 定义右栏、文件行、状态块与下载链接的视觉规则 | `.insp-rail` :205；`.insp-panel` :206；`.insp-body` :209；`.insp-head` :213；`.exec-row` :233；`.exec-title` :239；`.overview-empty` :823；`.state-block` :893；`.download-link` :1052；抽屉档覆盖 :1375-1378 | `tokens.css` | N/A |
| backend/cmd/simo/m11_test.go | 测试·集成 | 断言会话文件聚合、过滤与既有分页接口 | `TestM11SessionFilesAggregation` :11；kind 白名单断言 :41-43；artifact 与 upload 计数 :53-55；上传过滤 :61-70 | chat 模块、tasks 模块、httpserver | N/A |
| frontend/src/components/RightPanel.test.tsx | 测试·组件 | 断言右栏初始渲染、标签数量与顺序、当前标签语义 | `.insp-rail button` 数量 :25；标签顺序 :26；`aria-current` 断言 :206 | `./library`、testing-library | N/A |
| frontend/src/components/files.tsx | 前端·组件（未实现） | 文件页的列表、筛选与空态、加载、错误渲染 | 未实现；验收标准见 `specs/product/P4-FILE/spec.md:37-55`，试点实现计划由当次变更包提供 | 计划依赖 `../api`、`../types`、`./components.css` | N/A |
| scripts/ac/AC-FILE-001-01.mjs 至 AC-FILE-001-06.mjs | 测试·AC 脚本（未实现） | 把六条验收标准落成可执行断言 | 未实现，计划路径 `scripts/ac/AC-FILE-001-01.mjs` 至 `scripts/ac/AC-FILE-001-06.mjs` | 计划依赖 `scripts/run-ac.mjs`，端口由当次试点分配，不写死 | N/A |

补充说明：`git` 不在当前 PATH，无法查提交历史，最近变更列统一写 N/A；基线没有 `getSessionFiles`、文件页组件与 AC 脚本，按计划路径单独登记，不计入现有符号；`message_attachments` 只有 message_id 索引，按 upload_id 取最早消息会走小表扫描。
