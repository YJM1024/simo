# FILE 域前端长期规范

- 域代码：FILE
- 版本：v0.1.0
- 日期：2026-11-29
- 来源变更：CHG-FILE-001
- 状态：候选稿

## 1 模块边界与落点

| 文件 | 模块职责 | 边界 | 来源 |
|---|---|---|---|
| frontend/src/components/library.tsx | 右栏壳与标签渲染 | 提供第四个标签、文件页分支与 props；概览、任务、交付物内容保持原职责 | frontend.md:23、106-108 |
| frontend/src/components/tasks.tsx | 右栏标签页 | 承载 FilesTab 的筛选、四态与行渲染；复用 formatBytes 与 formatClock | frontend.md:24、110 |
| frontend/src/app.tsx | 应用状态与加载编排 | 持有文件页状态、加载、切会话清理、切标签触发与重试 | frontend.md:25、111-114 |
| frontend/src/api.ts | HTTP 封装 | 提供 getSessionFiles；readBody 兼容对象 error.message 与字符串 error | frontend.md:26、115-116 |
| frontend/src/types.ts | 类型定义 | 提供 SessionFile、SessionFileKind、SessionFilesPayload | frontend.md:27、117 |
| frontend/src/components/components.css | 样式 | 提供文件筛选、行、空态与错误态样式 | frontend.md:28、118 |
| frontend/src/components/RightPanel.test.tsx | 组件测试 | 断言右栏标签数量、顺序与文件页四态 | frontend.md:29、119 |

组件依赖方向为 app 到 api 与 library，library 到 tasks 与 types，tasks 到 types；组件内不直接 fetch，禁止反向依赖（来源：frontend.md:88）。

## 2 组件与状态

| 组件或状态 | 形状 | 职责 | 来源 |
|---|---|---|---|
| RightTab | 联合类型包含 overview、tasks、deliverables、files | 文件页为第四标签，key 为 files | frontend.md:42、106 |
| RIGHT_TABS | 常量数组，文件项排第四 | 名称「文件」，图标为 18×18 内联 SVG | frontend.md:42、106 |
| RightPanelProps | 增加 files、fileKind、filesLoading、filesError、onFileKindChange、onRetryFiles | 把数据与回调注入文件页 | frontend.md:38、107-108 |
| FilesTab | props 为 files、kind、loading、error、onKindChange、onRetry | 渲染筛选、列表、空态、加载态与错误态 | frontend.md:37 |
| app 文件页状态 | fileKind、files、filesLoading、filesError | 切会话清空，切到文件标签首次加载，重试重发 | frontend.md:38、45 |
| 请求序号 | 每次加载或筛选生成新序号 | 丢弃旧请求的迟到响应，不让旧错误覆盖新状态 | frontend.md:45、59 |

## 3 接口契约

| 项 | 契约 | 来源 |
|---|---|---|
| 端点 | GET /api/sessions/{sessionId}/files | frontend.md:35 |
| kind | 可选；空串时不拼 query，取值只允许 artifact、upload、workspace | frontend.md:35、43 |
| 响应 | `{ok:true,files:[...],total:N}`，files 为空时为空数组 | frontend.md:35；backend.md:32 |
| 文件字段 | 每项九字段：`id/kind/name/mime/size/createdAt/source/previewUrl/downloadUrl` | frontend.md:35；backend.md:32 |
| 错误映射 | 400、404、500 抛 ApiError；对象 error 取 message 与 code | frontend.md:35-36、62 |
| 字符串错误 | body.error 为字符串时保留统一文案「请求失败（状态码），请稍后重试」 | frontend.md:36、62 |

`getSessionFiles` 接收 sessionId 与可选 kind，返回 SessionFilesPayload；kind 为空串时不生成空参数（来源：frontend.md:35、116）。

## 4 列表、筛选与状态

- 文件标签排在概览、任务、交付物之后，入口锚点为 `nav.insp-rail button[aria-label="文件"]`；刷新回概览，不恢复文件标签（来源：frontend.md:42）。
- 筛选下拉的 aria-label 为「文件类型筛选」，选项依次为全部、产物、上传、工作区文件，值为 ''、artifact、upload、workspace；选择全部时不带 kind（来源：frontend.md:43）。
- 状态互斥，根节点 `[data-file-page][data-state]` 的 data-state 取 loading、ready、empty、error；加载态显示 4 行骨架与「文件加载中…」，文件行数为 0（来源：frontend.md:44）。
- 切会话时清空列表、把筛选重置为全部，并中止未完成请求；旧请求的迟到响应不渲染（来源：frontend.md:45）。
- 行高 48，带 `[data-file-row]`，不可点、不可聚焦；显示名称，元信息依次为类型、大小、时间（来源：frontend.md:46）。
- 类型显示为产物、上传或工作区文件；大小按 B/KB/MB 保留 1 位小数；时间用 MM-DD HH:mm，跨年用 YYYY-MM-DD（来源：frontend.md:46；design.md:59）。
- 列表顺序与接口一致，行数等于 files.length；筛选只改结果集，不改变排序（来源：frontend.md:46、49；design.md:59）。
- 空态带 `[data-file-empty]`，标题「这个会话还没有文件」，说明「产物、上传与工作区文件会出现在这里。」，行数 0，面板头计数 0，脚右「—」（来源：frontend.md:47）。
- 面板头计数取 files.length（文案「N 个」）；面板脚左「按创建时间排序」，右为最近 createdAt 的 HH:MM，无文件时为「—」（来源：frontend.md:49）。
- 响应式沿用右栏：760–1023 为抽屉，<760 不渲染该页，宽档与抽屉档共用同一 DOM 与选择器（来源：frontend.md:49；design.md:57）。

## 5 错误处理

| 情形 | 界面与行为 | 重试 | 来源 |
|---|---|---|---|
| 400 非法 kind | 下拉只有四项，不含 docx，界面不产生该请求 | 不重试 | frontend.md:55 |
| 404 会话不存在 | 显示「会话不存在」，行数 0，不渲染空态 | 不重试 | frontend.md:56 |
| 500 | 显示「文件加载失败」与「接口暂时不可用。」，行数 0 | 点「重试」重发整次请求，请求计数加 1 | frontend.md:57 |
| 网络错误 | 显示「网络已断开，检查连接后点重试」 | 可点「重试」 | frontend.md:58 |
| 迟到响应 | 用请求序号丢弃旧响应，不覆盖新会话或新筛选 | 不自动重试 | frontend.md:59 |
| 403 | 不返回，FILE 域不设权限模型 | 不适用 | frontend.md:60 |

错误态必须带 `[data-file-error]`；404 与离线不渲染重试按钮；500 与离线显示 `button[data-retry]`（来源：frontend.md:48、56-58）。

非法 kind 的接口 400 文案逐字为 `kind 只支持 artifact|upload|workspace`；会话不存在时为 `会话不存在`（来源：frontend.md:55-56；product.md:39）。

## 6 可访问性与选择器

| 项 | 规则 | 来源 |
|---|---|---|
| 竖条按钮 | 32×32，aria-label「文件」，当前项 aria-current，左右缘竖条标识选中 | frontend.md:88；design.md:38 |
| Tab 顺序 | 四个竖条按钮、收起按钮、筛选下拉、重试按钮；文件行不进 Tab 序列 | frontend.md:88；design.md:57 |
| 键盘 | 竖条 Enter 与 Space 切换并展开；重试按钮 Enter 与 Space 触发，请求中禁用 | frontend.md:88；design.md:57 |
| 焦点 | 竖条、下拉、重试有 2px focus 环并外偏移 2；行不可聚焦 | frontend.md:88；design.md:38-41 |
| 错误语义 | 错误态使用 role=alert；错误标题与说明可被读屏连续读取 | frontend.md:88 |
| 选择器 | `nav.insp-rail button[aria-label="文件"]`、`[data-file-page][data-state]`、`[data-file-row]`、`[data-file-empty]`、`[data-file-error]`、`button[data-retry]`、`select[aria-label="文件类型筛选"]` | frontend.md:42-49；design.md:57 |
| 对比度 | 正文与元信息不低于 4.5:1；faint 只用于非当前图标 | frontend.md:88；design.md:87 |

## 7 样式与响应式

| 项 | 规则 | 来源 |
|---|---|---|
| 命名 | 组件用 PascalCase，tab key 用 files，样式前缀 file- | frontend.md:88 |
| 行布局 | 280 宽内名称单行省略，元信息压缩为一行，行高 48 | frontend.md:46；design.md:22、40 |
| 筛选行 | 下拉高 32，上下内边距 8，全档占满内容宽 | design.md:39 |
| 状态区 | 空态左右 16、上下 32；错误态左右 16、上下 24 | design.md:42-43 |
| 骨架 | 4 行，每行两条 12 高圆角条，宽 60% 与 40% | design.md:53、91 |
| 动效 | 悬停与标签替换 120ms，抽屉 160ms；reduced-motion 时 0ms | design.md:86 |

## 8 测试契约

| 层级 | 必须覆盖 | 来源 |
|---|---|---|
| 单元 | getSessionFiles 的 URL 与 kind 省略；readBody 对象与字符串两路；FilesTab 四态、筛选四选项、重试回调；RightPanel 四按钮；App 切会话清空、筛选重发、重试计数 | frontend.md:73 |
| 集成 | 入口、3 行、空态、500 重试 1→2、400 下拉无 docx、404 文案 | frontend.md:73 |
| 类型 | TypeScript 类型检查无错误 | frontend.md:73 |
| 覆盖率 | 改动行覆盖率不低于 95%，未改动行与文件不计分母；单元与集成分别计算 | frontend.md:79-81 |
| 通过标准 | 单元、集成、端到端全部通过，无 fail，skip 不计为通过 | frontend.md:81 |

## 9 不变量与代码落点

| 不变量 | 内容 | 来源 |
|---|---|---|
| 标签数量 | 右栏固定四个标签，文件排第四，其它三个不变 | frontend.md:42；design.md:30 |
| 列表一致 | 行数等于 files.length，顺序与接口一致 | frontend.md:46、49 |
| 状态互斥 | loading、ready、empty、error 四态只渲染一个 | frontend.md:44 |
| 空结果 | files 为空数组时显示空态，不显示假总数 | frontend.md:47 |
| 错误文案 | 400 与会话不存在显示接口原文；500 与离线使用固定文案 | frontend.md:55-58 |
| 迟到响应 | 旧请求不覆盖新会话或新筛选 | frontend.md:45、59 |
| 无假控件 | 行不可点、不可聚焦，不提供预览、下载与分页入口 | design.md:24、40 |

本文件依据变更包内 frontend.md 第 23-29、35-49、55-62、73-88、106-119 行，以及 design.md 与 product.md 的对应行整理；组件落点、符号与行号以 `code-map.md` 为准，接口字段与错误行为以 `backend.md` 为准。
